package main

import (
	"context"
	"net"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"

	"opengv/internal/host"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

func TestStunServersFromKeepsOnlySTUN(t *testing.T) {
	options := nat.ProbeOptions{ICEServers: []webrtc.ICEServer{
		{URLs: []string{"stun:203.0.113.7:3478", "turn:203.0.113.7:3478"}},
		{URLs: []string{"stuns:203.0.113.9:5349"}},
	}}
	got := stunServersFrom(options)
	want := []string{"stun:203.0.113.7:3478", "stuns:203.0.113.9:5349"}
	if len(got) != len(want) {
		t.Fatalf("STUN 列表：%v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("STUN 列表第 %d 项：%q != %q", i, got[i], want[i])
		}
	}
	if len(stunServersFrom(nat.ProbeOptions{})) != 0 {
		t.Fatal("没有 ICE 服务器时不应给出 STUN 地址")
	}
}

func TestDesktopPunchStartWithoutSTUNStaysOnICE(t *testing.T) {
	p := newDesktopPunch(nil)
	sent := false
	p.start(context.Background(), nil, func(uint32, []byte) error {
		sent = true
		return nil
	})
	if sent {
		t.Fatal("没有映射时不应发送报价")
	}
	if status := p.Status(); !strings.Contains(status, "STUN 映射失败") {
		t.Fatalf("状态应说明留在 ICE：%q", status)
	}
}

func TestDesktopPunchRequiresMediaSupport(t *testing.T) {
	p := newDesktopPunch(nil)
	legacy := "v1 " + nat.FormatPunchEndpoints([]netip.AddrPort{netip.AddrPortFrom(netip.IPv6Loopback(), 1)})
	for _, msg := range []string{legacy, "v1 -", "v2 -", "v3 media-only", host.PunchMediaReady + " extra"} {
		p.receive(t.Context(), msg, func(uint32, []byte) error {
			t.Error("sent an offer without explicit media support")
			return nil
		})
	}
	if p.Status() != "" {
		t.Fatal("unsolicited answer started a punch")
	}
}

// Check immediate, late and duplicate replies without using any real ICE
// configuration. Even an immediate reply can arrive before send returns.
func TestDesktopPunchReplies(t *testing.T) {
	for _, answer := range []string{"refusal", "legacy", "send failure", "cancel", "link closed"} {
		t.Run(answer, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			ice := newControllerPunchICE()
			link := nat.NewSwitchLink(ice, true)
			defer link.Close()
			p := newDesktopPunch(link)
			want := "对端未接受"
			var local netip.AddrPort
			p.start(ctx, []string{controllerPunchSTUN(t)}, func(typ uint32, payload []byte) error {
				if typ != proto.CtrlPunchOffer || len(payload) <= 4 {
					t.Fatal("missing offer")
				}
				_, _, mappings, err := host.ParsePunchOffer(string(payload[4:]))
				if err != nil || !mappings[0].Addr().IsLoopback() {
					t.Fatal("unexpected test mapping")
				}
				local = mappings[0]
				switch answer {
				case "send failure":
					want = "无法发送报价"
					return nat.ErrDesktopClosed
				case "cancel":
					want = "继续使用 ICE"
					cancel()
				case "link closed":
					want = "继续使用 ICE"
					link.Close()
				case "legacy":
					p.receive(ctx, "v1 "+local.String(), nil)
				default:
					p.receive(ctx, host.FormatPunchAnswer(nil), nil)
					p.receive(ctx, host.FormatPunchAnswer(mappings), nil)
				}
				return nil
			})
			if !local.IsValid() || !strings.Contains(p.Status(), want) || link.Swaps() != 0 {
				t.Fatal("failed negotiation did not leave ICE intact")
			}
			p.receive(ctx, host.FormatPunchAnswer([]netip.AddrPort{local}), nil)
			if p.reply != nil || !strings.Contains(p.Status(), want) {
				t.Fatal("late answer revived an attempt")
			}
			// Bind the same local port immediately. No long-lived session
			// teardown should be required to release a failed attempt.
			rebound, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(local))
			if err != nil {
				t.Fatal("mapping socket still held after negotiation failed")
			}
			rebound.Close()
		})
	}
}

func controllerPunchSTUN(t *testing.T) string {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal("loopback STUN unavailable")
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		b := make([]byte, 1500)
		for {
			n, a, err := conn.ReadFromUDP(b)
			if err != nil {
				return
			}
			if response := nat.BuildBindingResponse(b[:n], a); len(response) > 0 {
				_, _ = conn.WriteToUDP(response, a)
			}
		}
	}()
	t.Cleanup(func() { conn.Close(); <-done })
	return conn.LocalAddr().String()
}

type controllerPunchICE struct {
	nat.DesktopLink
	in, out chan nat.DesktopMessage
	done    chan struct{}
	once    sync.Once
}

func newControllerPunchICE() *controllerPunchICE {
	return &controllerPunchICE{
		in: make(chan nat.DesktopMessage, 8), out: make(chan nat.DesktopMessage, 8), done: make(chan struct{}),
	}
}

func (i *controllerPunchICE) Close()                { i.once.Do(func() { close(i.done) }) }
func (i *controllerPunchICE) Done() <-chan struct{} { return i.done }
func (i *controllerPunchICE) ReadControl(ctx context.Context) (nat.DesktopMessage, error) {
	select {
	case m := <-i.in:
		return m, nil
	case <-ctx.Done():
		return nat.DesktopMessage{}, ctx.Err()
	case <-i.done:
		return nat.DesktopMessage{}, nat.ErrDesktopClosed
	}
}
func (i *controllerPunchICE) ReadVideoFragment(ctx context.Context) ([]byte, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}
func (i *controllerPunchICE) ReadAudioPacket(ctx context.Context) ([]byte, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}
func (i *controllerPunchICE) WriteControl(ctx context.Context, typ uint32, payload []byte) error {
	select {
	case i.out <- nat.DesktopMessage{Type: typ, Payload: payload}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestDesktopPunchControlReaderStaysLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	server := controllerPunchSTUN(t)
	setPunchSTUN([]string{server})
	defer setPunchSTUN(nil)
	ice := newControllerPunchICE()
	client := nat.NewSwitchLink(ice, true)
	defer client.Close()
	p := newDesktopPunch(client)
	l := &liveLink{desktop: client, desktopCtx: ctx, punch: p}
	finished := make(chan error, 1)
	go func() { finished <- l.readDesktopControl(ctx) }()
	defer func() {
		client.Close()
		<-finished
	}()
	notify := func(msg string) {
		ice.in <- nat.DesktopMessage{Type: proto.CtrlPunchAnswer, Payload: proto.Blob([]byte(msg))}
	}
	notify(host.PunchMediaReady)
	notify(host.PunchMediaReady)
	var offer nat.DesktopMessage
	select {
	case offer = <-ice.out:
	case <-ctx.Done():
		t.Fatal("no offer after capability announcement")
	}
	if offer.Type != proto.CtrlPunchOffer || len(offer.Payload) < 4 {
		t.Fatal("expected a media offer")
	}
	key, _, remote, err := host.ParsePunchOffer(string(offer.Payload[4:]))
	if err != nil || !remote[0].Addr().IsLoopback() {
		t.Fatal("unexpected media offer")
	}

	// The simulated receiver delays starting its half of Punch. The answer
	// and a subsequent pong must both be handled during that wait.
	receiver := nat.NewSwitchLink(newControllerPunchICE(), false)
	defer receiver.Close()
	released, err := receiver.PunchMedia(ctx, []string{server}, key, func(_ context.Context, local []netip.AddrPort) ([]netip.AddrPort, error) {
		l.pingMu.Lock()
		l.pendingPing = time.Now()
		l.pingMu.Unlock()
		notify(host.FormatPunchAnswer(local))
		ice.in <- nat.DesktopMessage{Type: proto.CtrlPong}
		for {
			l.pingMu.Lock()
			pending := !l.pendingPing.IsZero()
			l.pingMu.Unlock()
			if !pending {
				break
			}
			select {
			case <-ctx.Done():
				t.Fatal("punch blocked the reliable control reader")
			case <-time.After(time.Millisecond):
			}
		}
		return remote, nil
	})
	if err != nil {
		t.Fatal("simulated receiver could not punch")
	}
	waitStatus := func(want string) {
		t.Helper()
		for !strings.Contains(p.Status(), want) {
			select {
			case <-ctx.Done():
				t.Fatal("media status did not follow the route")
			case <-time.After(time.Millisecond):
			}
		}
	}
	waitStatus("音视频已直连")
	if err := l.send(proto.CtrlKeyframe, nil); err != nil || len(ice.out) != 1 || (<-ice.out).Type != proto.CtrlKeyframe {
		t.Fatal("duplicate offer or control no longer sent on ICE")
	}
	receiver.Close()
	select {
	case <-released:
	default:
		t.Fatal("media socket outlived the owning switch")
	}
	waitStatus("已返回 ICE")
	if client.Swaps() != 2 || l.send(proto.CtrlKeyframe, nil) != nil || len(ice.out) != 1 {
		t.Fatal("no ICE control after media fallback")
	}
}
