package host

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"

	"opengv/internal/nat"
	"opengv/internal/proto"
)

// stubLink stands in for the ICE transport: it records the answer the receiver
// sends and keeps a Done channel the switch can watch.
type stubLink struct {
	answers chan string
	done    chan struct{}
	once    sync.Once
}

func newStubLink() *stubLink {
	return &stubLink{answers: make(chan string, 4), done: make(chan struct{})}
}

func (l *stubLink) WriteControl(ctx context.Context, typ uint32, body []byte) error {
	if typ == proto.CtrlPunchAnswer && len(body) >= 4 {
		select {
		case l.answers <- string(body[4:]):
		default:
		}
	}
	return nil
}

func (l *stubLink) ReadControl(ctx context.Context) (nat.DesktopMessage, error) {
	<-l.done
	return nat.DesktopMessage{}, nat.ErrDesktopClosed
}

func (l *stubLink) WriteVideoFrame(ctx context.Context, id uint16, frame []byte) error { return nil }
func (l *stubLink) ReadVideoFragment(ctx context.Context) ([]byte, error) {
	<-l.done
	return nil, nat.ErrDesktopClosed
}
func (l *stubLink) WriteAudioPacket(ctx context.Context, b []byte) error { return nil }
func (l *stubLink) ReadAudioPacket(ctx context.Context) ([]byte, error) {
	<-l.done
	return nil, nat.ErrDesktopClosed
}
func (l *stubLink) Route() (nat.ProbeResult, error) { return nat.ProbeResult{}, errors.New("no route") }
func (l *stubLink) LocalCandidates() nat.LocalCandidateSet {
	return nat.LocalCandidateSet{}
}
func (l *stubLink) DirectOnly() bool      { return false }
func (l *stubLink) Done() <-chan struct{} { return l.done }
func (l *stubLink) Close()                { l.once.Do(func() { close(l.done) }) }

// startHostSTUN answers binding requests so both punch sides can learn a mapping.
func startHostSTUN(t *testing.T) (string, func()) {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("监听假 STUN 服务：%v", err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 1500)
		for {
			n, from, err := conn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			if resp := nat.BuildBindingResponse(append([]byte(nil), buf[:n]...), from); len(resp) > 0 {
				_, _ = conn.WriteToUDP(resp, from)
			}
		}
	}()
	return conn.LocalAddr().String(), func() {
		_ = conn.Close()
		<-done
	}
}

// A simulated ordered ICE pair. Media is observable independently of control.
type punchICE struct {
	*stubLink
	in, out      chan nat.DesktopMessage
	video, audio chan []byte
}

func (l *punchICE) ReadControl(ctx context.Context) (nat.DesktopMessage, error) {
	select {
	case m := <-l.in:
		return m, nil
	case <-ctx.Done():
		return nat.DesktopMessage{}, ctx.Err()
	case <-l.done:
		return nat.DesktopMessage{}, nat.ErrDesktopClosed
	}
}

func (l *punchICE) WriteControl(ctx context.Context, typ uint32, b []byte) error {
	select {
	case l.out <- nat.DesktopMessage{Type: typ, Payload: bytes.Clone(b)}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-l.done:
		return nat.ErrDesktopClosed
	}
}

func (l *punchICE) Route() (nat.ProbeResult, error) { return turnPair, nil }
func (l *punchICE) WriteVideoFrame(_ context.Context, _ uint16, b []byte) error {
	l.video <- bytes.Clone(b)
	return nil
}
func (l *punchICE) WriteAudioPacket(_ context.Context, b []byte) error {
	l.audio <- bytes.Clone(b)
	return nil
}
func (l *punchICE) ReadVideoFragment(ctx context.Context) ([]byte, error) {
	select {
	case b := <-l.video:
		return b, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
func (l *punchICE) ReadAudioPacket(ctx context.Context) ([]byte, error) {
	select {
	case b := <-l.audio:
		return b, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestRunPunchMediaOnly(t *testing.T) {
	wasEnabled := PunchEnabled()
	EnablePunch(true)
	defer EnablePunch(wasEnabled)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	server, stop := startHostSTUN(t)
	defer stop()

	in, out := make(chan nat.DesktopMessage, 8), make(chan nat.DesktopMessage, 8)
	video, audio := make(chan []byte, 4), make(chan []byte, 4)
	clientICE := &punchICE{newStubLink(), in, out, video, audio}
	hostICE := &punchICE{newStubLink(), out, in, video, audio}
	client := nat.NewSwitchLink(clientICE, true)
	defer client.Close()
	host := nat.NewSwitchLink(hostICE, false)
	s, _ := remoteProfile(t)
	s.desktop.peer, s.desktop.ctx = host, ctx
	stopped := make(chan error, 1)
	go func() { stopped <- s.desktopControlLoop(ctx) }()
	defer func() {
		host.Close()
		if err := <-stopped; !errors.Is(err, nat.ErrDesktopClosed) {
			t.Error("unexpected end of control session")
		}
	}()

	receive := func(typ uint32) []byte {
		t.Helper()
		m, err := client.ReadControl(ctx)
		if err != nil || m.Type != typ {
			t.Fatalf("expected ICE control %d, got %d", typ, m.Type)
		}
		return m.Payload
	}
	ping := func() {
		t.Helper()
		if err := client.WriteControl(ctx, proto.CtrlPing, nil); err != nil {
			t.Fatal("ICE ping failed")
		}
		receive(proto.CtrlPong)
	}
	if !bytes.Equal(receive(proto.CtrlPunchAnswer), proto.Blob([]byte(PunchMediaReady))) {
		t.Fatal("receiver did not advertise media-only support")
	}
	var key nat.ProbeKey
	if _, err := rand.Read(key[:]); err != nil {
		t.Fatal("failed to prepare test key")
	}
	// A v1 or malformed proposal must not take the switch or end control.
	legacy := "v1 " + FormatPunchOffer(key, nil, []netip.AddrPort{netip.AddrPortFrom(netip.IPv6Loopback(), 1)})[3:]
	for _, offer := range []string{legacy, "unsupported"} {
		if client.WriteControl(ctx, proto.CtrlPunchOffer, proto.Blob([]byte(offer))) != nil {
			t.Fatal("could not send legacy request")
		}
		ping()
	}
	if host.Swaps() != 0 || s.relayLimit() == 0 {
		t.Fatal("incompatible offer changed the ICE route")
	}

	mediaCtx, cancelMedia := context.WithCancel(ctx)
	defer cancelMedia()
	released, err := client.PunchMedia(mediaCtx, []string{server}, key, func(_ context.Context, local []netip.AddrPort) ([]netip.AddrPort, error) {
		offer := proto.Blob([]byte(FormatPunchOffer(key, []string{server}, local)))
		for range 2 { // A duplicate must not open a second receiver.
			if err := client.WriteControl(ctx, proto.CtrlPunchOffer, offer); err != nil {
				return nil, err
			}
		}
		answer := receive(proto.CtrlPunchAnswer)
		ping()
		return ParsePunchAnswer(string(answer[4:])), nil
	})
	if err != nil {
		t.Fatal("two-sided loopback punch failed")
	}
	waitRoute := func(swaps uint64, direct bool) {
		t.Helper()
		for host.Swaps() != swaps || client.Swaps() != swaps {
			select {
			case <-ctx.Done():
				t.Fatalf("missing route change. host %d, controller %d", host.Swaps(), client.Swaps())
			case <-time.After(time.Millisecond):
			}
		}
		for _, link := range []*nat.SwitchLink{host, client} {
			route, err := link.Route()
			if err != nil || route.ConfirmedDirect() != direct || link.DirectOnly() || (direct && route.EchoRTT <= 0) {
				t.Fatal("media path or original ICE consent was reported incorrectly")
			}
		}
		if (s.relayLimit() == 0) != direct {
			t.Fatal("relay ceiling did not track the media route")
		}
		ping()
	}
	waitRoute(1, true)
	for _, ice := range []*punchICE{clientICE, hostICE} {
		select {
		case <-ice.Done():
			t.Fatal("replaced the ICE control link")
		default:
		}
	}

	frame := []byte("test-video")
	audioPacket := make([]byte, 7)
	binary.LittleEndian.PutUint16(audioPacket, proto.AudioMagic)
	binary.LittleEndian.PutUint16(audioPacket[4:], 1)
	if !s.desktop.sendVideo(s, frame) {
		t.Fatal("direct frame failed")
	}
	s.desktop.sendAudio(audioPacket)
	got, err := client.ReadVideoFragment(ctx)
	if err != nil || len(got) != 10+len(frame) || !bytes.Equal(got[10:], frame) {
		t.Fatal("expected a direct video fragment")
	}
	got, err = client.ReadAudioPacket(ctx)
	if err != nil || !bytes.Equal(got, audioPacket) {
		t.Fatal("direct audio did not arrive")
	}

	// A cancelled UDP context sends no close datagram. The other side must
	// notice the idle path even without media readers or further writes.
	select {
	case <-released:
		t.Fatal("borrowed socket closed at the end of setup")
	default:
	}
	cancelMedia()
	select {
	case <-released:
	case <-ctx.Done():
		t.Fatal("controller socket not released")
	}
	waitRoute(2, false)
	if s.desktop.sendVideo(s, frame) || !s.requestIDR.Load() {
		t.Fatal("over-cap frame escaped to relay on fallback")
	}
	s.publishProfile(videoProfile{30, 5000})
	if !s.desktop.sendVideo(s, frame) {
		t.Fatal("ICE video did not resume at the relay ceiling")
	}
	s.desktop.sendAudio(audioPacket)
	if got, err := client.ReadVideoFragment(ctx); err != nil || !bytes.Equal(got, frame) {
		t.Fatal("ICE video did not arrive")
	}
	if got, err := client.ReadAudioPacket(ctx); err != nil || !bytes.Equal(got, audioPacket) {
		t.Fatal("ICE audio did not arrive")
	}
}
