package host

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"net"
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

type recordSwapper struct{ got chan nat.DesktopLink }

func (s *recordSwapper) Swap(next nat.DesktopLink) error {
	s.got <- next
	return nil
}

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

// TestRunPunchSwapsSessionOntoDirect exercises the receiver half against a real
// controller half over loopback: offer, STUN mapping, mutual punch, channel,
// swap, and a control round trip on the punched path.
func TestRunPunchSwapsSessionOntoDirect(t *testing.T) {
	EnablePunch(true)
	t.Cleanup(func() { EnablePunch(false) })
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	server, stop := startHostSTUN(t)
	defer stop()

	controller, err := nat.DiscoverMapping(ctx, []string{"stun:" + server}, time.Second)
	if err != nil {
		t.Fatalf("控制器映射：%v", err)
	}
	defer controller.Close()

	var token nat.ProbeKey
	if _, err := rand.Read(token[:]); err != nil {
		t.Fatalf("令牌：%v", err)
	}
	stub := newStubLink()
	swapper := &recordSwapper{got: make(chan nat.DesktopLink, 1)}
	s := &session{desktop: &desktopMediaLink{ctx: ctx, peer: stub, switcher: swapper}}
	offer := FormatPunchOffer(token, []string{"stun:" + server}, controller.Endpoints())
	if err := s.punchOffer(offer); err != nil {
		t.Fatalf("接收报价：%v", err)
	}

	var answer string
	select {
	case answer = <-stub.answers:
	case <-time.After(10 * time.Second):
		t.Fatal("接收端没有回答打洞报价")
	}
	endpoints := ParsePunchAnswer(answer)
	if len(endpoints) == 0 {
		t.Fatalf("接收端应答没有地址：%q", answer)
	}

	ips, ports := nat.PunchTargets(endpoints)
	result, err := nat.Punch(ctx, nat.PunchOptions{
		Token: token[:], RemoteIPs: ips, Ports: ports,
		Conns: []net.PacketConn{controller.Conn}, Interval: 100 * time.Millisecond,
		Timeout: 5 * time.Second, RequireMutual: true,
	})
	if err != nil {
		t.Fatalf("控制器打洞：%v", err)
	}
	channel, err := nat.OpenDirectChannel(nat.DirectOptions{
		Context: ctx, Result: result, Key: token, Epoch: nat.EpochFromToken(token[:]),
		Controller: true, Keepalive: 2 * time.Second, Idle: 8 * time.Second,
	})
	if err != nil {
		t.Fatalf("控制器直连通道：%v", err)
	}
	direct := nat.NewDirectPeer(channel, true, result.Local, result.Remote)
	defer direct.Close()

	var swapped nat.DesktopLink
	select {
	case swapped = <-swapper.got:
	case <-time.After(10 * time.Second):
		t.Fatal("接收端没有切换传输")
	}
	defer swapped.Close()

	readCtx, readCancel := context.WithTimeout(ctx, 5*time.Second)
	defer readCancel()
	payload := proto.Blob([]byte("punch-ok"))
	if err := direct.WriteControl(readCtx, proto.CtrlClipText, payload); err != nil {
		t.Fatalf("控制器在打洞路径上发送：%v", err)
	}
	msg, err := swapped.ReadControl(readCtx)
	if err != nil {
		t.Fatalf("接收端读取打洞路径：%v", err)
	}
	if msg.Type != proto.CtrlClipText || !bytes.Equal(msg.Payload, payload) {
		t.Fatalf("打洞路径消息不一致：%d %q", msg.Type, msg.Payload)
	}

	reply := proto.Blob([]byte("punch-reply"))
	if err := swapped.WriteControl(readCtx, proto.CtrlClipText, reply); err != nil {
		t.Fatalf("接收端在打洞路径上回复：%v", err)
	}
	back, err := direct.ReadControl(readCtx)
	if err != nil {
		t.Fatalf("控制器读取回复：%v", err)
	}
	if back.Type != proto.CtrlClipText || !bytes.Equal(back.Payload, reply) {
		t.Fatalf("回复消息不一致：%d %q", back.Type, back.Payload)
	}
}
