package webnative

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"opengv/internal/proto"
)

// These counterparts only record bytes on net.Pipe / numeric loopback. They
// never access a capture device, execute input or start the native host.
const testPassword = "synthetic-code"

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func word(t *testing.T, c net.Conn, want uint32) {
	t.Helper()
	got, err := proto.ReadType(c)
	must(t, err)
	if got != want {
		t.Fatalf("wire word=%d want=%d", got, want)
	}
}

func message(t *testing.T, c net.Conn, typ uint32, data []byte) {
	t.Helper()
	must(t, proto.WriteMsg(c, typ, data))
}

func authResult(t *testing.T, c net.Conn, code uint32) {
	t.Helper()
	message(t, c, proto.CtrlAuthResult, proto.U32(code))
}

func credential(t *testing.T, c net.Conn) {
	t.Helper()
	word(t, c, proto.CtrlAuthReq)
	b, err := proto.ReadBlob(c, 63)
	must(t, err)
	if string(b) != testPassword {
		t.Fatal("wrong synthetic credential framing")
	}
}

func waitFor[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case val := <-ch:
		return val
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for fixture")
	}
	var zero T
	return zero
}

func quiet(t *testing.T, c net.Conn) {
	t.Helper()
	must(t, c.SetReadDeadline(time.Now().Add(25*time.Millisecond)))
	var b [1]byte
	n, err := c.Read(b[:])
	var ne net.Error
	if n != 0 || !errors.As(err, &ne) || !ne.Timeout() {
		t.Fatalf("client sent bytes before approval: n=%d err=%v", n, err)
	}
	must(t, c.SetReadDeadline(time.Now().Add(2*time.Second)))
}

func TestTargetAndCredentialBounds(t *testing.T) {
	for raw, want := range map[string]string{" 192.168.7.10 ": "192.168.7.10:47000", "10.1.2.3:65535": "10.1.2.3:65535", "172.16.0.1": "172.16.0.1:47000", "172.31.255.254:1": "172.31.255.254:1", "127.9.8.7": "127.9.8.7:47000"} {
		got, err := NormalizeTarget(raw)
		if err != nil || got != want {
			t.Fatalf("NormalizeTarget(%q)=%q,%v", raw, got, err)
		}
	}
	for _, raw := range []string{"", "localhost", "8.8.8.8:47000", "::1", "[::ffff:127.0.0.1]:80", "172.32.0.1", "10.2.3.4:0", "10.2.3.4:65536", "192.168.1.0/24", "127.0.0.1,10.1.1.1", "169.254.1.2", "255.255.255.255", "0.0.0.0:47000"} {
		if _, err := NormalizeTarget(raw); !errors.Is(err, errTarget) {
			t.Fatalf("admitted invalid target %q", raw)
		}
	}
	for _, pw := range []string{"", strings.Repeat("码", 22), strings.Repeat("x", 64)} {
		s, err := Dial(context.Background(), "127.0.0.1", pw, nil)
		if s != nil || err == nil || !strings.Contains(err.Error(), "63") {
			t.Fatalf("credential not rejected before dialing")
		}
	}
}

func TestAuthenticationRequiresPasswordThenConsent(t *testing.T) {
	cases := []struct {
		name      string
		codes     []uint32
		req, wait bool
		failure   string
	}{
		{"no-password", []uint32{proto.AuthOK}, false, false, errManual.Error()},
		{"wait-before-challenge", []uint32{proto.AuthWait}, false, false, errManual.Error()},
		{"no-confirmation", []uint32{proto.AuthRequired, proto.AuthOK}, true, false, errManual.Error()},
		{"no-password-retry", []uint32{proto.AuthRequired, proto.AuthRequired}, true, false, errManual.Error()},
		{"incorrect-code", []uint32{proto.AuthRequired, proto.AuthBad}, true, false, "协助码错误"},
		{"receiver-busy", []uint32{proto.AuthLocked}, false, false, "被控端已关闭远程协助或正忙"},
		{"declined", []uint32{proto.AuthRequired, proto.AuthWait, proto.AuthRejected}, true, true, "对方未同意本次连接"},
		{"unexpected-status", []uint32{proto.AuthRequired, 987654321}, true, false, errProtocol.Error()},
		{"duplicate-wait", []uint32{proto.AuthRequired, proto.AuthWait, proto.AuthWait}, true, true, errManual.Error()},
		{"approved", []uint32{proto.AuthRequired, proto.AuthWait, proto.AuthOK}, true, true, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client, host := net.Pipe()
			defer host.Close()
			defer client.Close()
			must(t, host.SetDeadline(time.Now().Add(2*time.Second)))
			await := make(chan struct{}, 1)
			result := make(chan error, 1)
			go func() {
				err := authenticate(client, testPassword, func() { await <- struct{}{} })
				client.Close()
				result <- err
			}()
			word(t, host, proto.CtrlHello)
			word(t, host, proto.ProtoVersion)
			quiet(t, host)
			for i, code := range tc.codes {
				authResult(t, host, code)
				if i == 0 && tc.req {
					credential(t, host)
					quiet(t, host)
				}
				if i == 1 && tc.wait {
					waitFor(t, await)
					quiet(t, host)
				}
			}
			err := waitFor(t, result)
			if tc.failure == "" {
				must(t, err)
			} else if err == nil || err.Error() != tc.failure {
				t.Fatalf("failure=%v want=%s", err, tc.failure)
			}
			var b [1]byte
			if n, err := host.Read(b[:]); n != 0 || !errors.Is(err, io.EOF) {
				t.Fatal("extra credentials/control sent")
			}
			select {
			case <-await:
				t.Fatal("unexpected consent notification")
			default:
			}
		})
	}
}

type dialResult struct {
	s   *Session
	err error
}

type loopHost struct {
	ctl          net.Conn
	video, audio *net.UDPConn
	binding      proto.MediaBinding
	consent      <-chan struct{}
	result       <-chan dialResult
	cancel       context.CancelFunc
}

func loopbackDial(t *testing.T) *loopHost {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	must(t, err)
	t.Cleanup(func() { l.Close() })
	must(t, l.SetDeadline(time.Now().Add(2*time.Second)))
	openUDP := func() *net.UDPConn {
		c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		must(t, err)
		t.Cleanup(func() { c.Close() })
		return c
	}
	f := &loopHost{video: openUDP(), audio: openUDP(), cancel: cancel}
	for i := range f.binding {
		f.binding[i] = byte(i + 1)
	}
	wait := make(chan struct{}, 1)
	result := make(chan dialResult, 1)
	f.consent = wait
	f.result = result
	go func() {
		s, err := Dial(ctx, l.Addr().String(), testPassword, func() { wait <- struct{}{} })
		result <- dialResult{s, err}
	}()
	f.ctl, err = l.AcceptTCP()
	must(t, err)
	t.Cleanup(func() { f.ctl.Close() })
	must(t, f.ctl.SetDeadline(time.Now().Add(3*time.Second)))
	word(t, f.ctl, proto.CtrlHello)
	word(t, f.ctl, proto.ProtoVersion)
	authResult(t, f.ctl, proto.AuthRequired)
	credential(t, f.ctl)
	authResult(t, f.ctl, proto.AuthWait)
	waitFor(t, f.consent)
	quiet(t, f.ctl)
	return f
}

func (f *loopHost) authorize(t *testing.T) {
	t.Helper()
	c := f.ctl
	authResult(t, c, proto.AuthOK)
	message(t, c, proto.CtrlHostInfo, proto.Blob([]byte("Loopback QA\r\n\x07")))
	message(t, c, proto.CtrlDisplayList, proto.DisplayList([]proto.DisplayDesc{{ID: 17, Width: 640, Height: 360, Name: "virtual"}}))
	word(t, c, proto.CtrlClientInfo)
	info, err := proto.ReadBlob(c, 8192)
	must(t, err)
	var caps map[string]any
	must(t, json.Unmarshal(info, &caps))
	if len(caps) != 2 || caps["deviceName"] != "OpenGV Web" || caps["mediaBindingV1"] != true {
		t.Fatalf("unexpected identity or privileges: %v", caps)
	}
	word(t, c, proto.CtrlSelectDisplay)
	word(t, c, 0)
	si := proto.ServerInfo{VideoPort: uint32(f.video.LocalAddr().(*net.UDPAddr).Port), AudioPort: uint32(f.audio.LocalAddr().(*net.UDPAddr).Port), Width: 640, Height: 360, FPS: 60, BitrateKbps: 900}
	message(t, c, proto.CtrlServerInfo, si.Marshal())
}

func (f *loopHost) admit(t *testing.T) (*Session, *net.UDPAddr) {
	t.Helper()
	f.authorize(t)
	message(t, f.ctl, proto.CtrlMediaBinding, f.binding[:])
	message(t, f.ctl, proto.CtrlVideoCodecData, proto.Blob(testAVCC))
	got := waitFor(t, f.result)
	must(t, got.err)
	s := got.s
	t.Cleanup(s.Close)
	if s.Info() != (Info{Peer: "Loopback QA", Width: 640, Height: 360, FPS: 60, Kbps: 900}) {
		t.Fatalf("unexpected metadata: %+v", s.Info())
	}
	punch := func(c *net.UDPConn, marker byte) *net.UDPAddr {
		t.Helper()
		must(t, c.SetReadDeadline(time.Now().Add(time.Second)))
		b := make([]byte, 100)
		n, addr, err := c.ReadFromUDP(b)
		must(t, err)
		if !f.binding.MatchesPunch(marker, b[:n]) || !addr.IP.Equal(f.ctl.RemoteAddr().(*net.TCPAddr).IP) {
			t.Fatal("unbound registration")
		}
		return addr
	}
	v := punch(f.video, proto.PunchVideo)
	punch(f.audio, proto.PunchAudio)
	return s, v
}

func (f *loopHost) noMedia(t *testing.T) {
	t.Helper()
	for _, c := range []*net.UDPConn{f.video, f.audio} {
		must(t, c.SetReadDeadline(time.Now().Add(15*time.Millisecond)))
		var b [64]byte
		n, _, err := c.ReadFromUDP(b[:])
		var ne net.Error
		if n != 0 || !errors.As(err, &ne) || !ne.Timeout() {
			t.Fatalf("unexpected media registration: n=%d err=%v", n, err)
		}
	}
}

func TestWaitingCancellationAndMediaBinding(t *testing.T) {
	t.Run("cancel-before-approval", func(t *testing.T) {
		f := loopbackDial(t)
		f.cancel()
		got := waitFor(t, f.result)
		if got.s != nil || !errors.Is(got.err, context.Canceled) {
			t.Fatalf("result %+v", got)
		}
		var b [1]byte
		if n, err := f.ctl.Read(b[:]); n != 0 || !errors.Is(err, io.EOF) {
			t.Fatalf("not disconnected: %v", err)
		}
		f.noMedia(t)
	})
	for _, name := range []string{"missing-binding", "zero-binding", "invalid-codec", "disconnect-before-binding", "oversize-config"} {
		t.Run(name, func(t *testing.T) {
			f := loopbackDial(t)
			f.authorize(t)
			want := errBinding
			switch name {
			case "missing-binding":
				message(t, f.ctl, proto.CtrlVideoCodecData, proto.Blob(nil))
			case "zero-binding":
				message(t, f.ctl, proto.CtrlMediaBinding, make([]byte, proto.MediaBindingSize))
			case "disconnect-before-binding":
				must(t, f.ctl.Close())
				want = errTransport
			case "oversize-config":
				message(t, f.ctl, proto.CtrlMediaBinding, f.binding[:])
				message(t, f.ctl, proto.CtrlVideoCodecData, proto.U32(maxConfigBytes+1))
				want = errProtocol
			case "invalid-codec":
				message(t, f.ctl, proto.CtrlMediaBinding, f.binding[:])
				message(t, f.ctl, proto.CtrlVideoCodecData, proto.Blob(testAVCC[:7]))
				want = errProtocol
			}
			got := waitFor(t, f.result)
			if got.s != nil || !errors.Is(got.err, want) {
				t.Fatalf("expected bounded protocol rejection: %+v", got)
			}
			f.noMedia(t)
		})
	}
}

func TestBoundLoopbackStreamAndInput(t *testing.T) {
	f := loopbackDial(t)
	s, v := f.admit(t)
	must(t, s.RequestKeyframe())
	must(t, s.RequestKeyframe())
	word(t, f.ctl, proto.CtrlKeyframe)
	for _, e := range []proto.InputEvent{{Type: proto.InMouseRel, P1: 3}, {Type: proto.InTouch}, {Type: proto.InMouseAbs, P1: -1}, {Type: proto.InMouseAbs, P2: 65536}, {Type: proto.InMouseBtn, P1: 4}, {Type: proto.InMouseWheel, P1: 361}, {Type: proto.InMouseWheel, P1: -90}, {Type: proto.InKey, P1: 0x41, P3: 2}, {Type: proto.InKey, P1: 999}, {Type: proto.CtrlTerminalOpen}} {
		if s.Input(e) == nil {
			t.Fatalf("unsafe event %+v", e)
		}
	}
	for _, e := range []proto.InputEvent{{Type: proto.InMouseAbs, P1: 0, P2: 65535}, {Type: proto.InMouseBtn, P1: 2, P2: 1}, {Type: proto.InMouseBtn, P1: 2, P2: 0}, {Type: proto.InMouseWheel, P1: -240}, {Type: proto.InKey, P1: 0x41, P2: 0x1e, P3: 1}, {Type: proto.InKey, P1: 0x41, P2: 0x1e, P3: 0}} {
		must(t, s.Input(e))
		word(t, f.ctl, proto.CtrlInputEvent)
		raw, err := proto.ReadN(f.ctl, 20)
		must(t, err)
		got, err := proto.ParseInputEvent(raw)
		must(t, err)
		if got != e {
			t.Fatalf("recorded input=%+v want=%+v", got, e)
		}
	}
	message(t, f.ctl, proto.CtrlPeerInfo, proto.Blob([]byte(`{"encoder":"synthetic"}`)))
	message(t, f.ctl, proto.CtrlPong, nil)
	message(t, f.ctl, proto.CtrlBitrate, proto.U32(1234))
	// An unrelated UDP source at the same IP is not the announced video port.
	other, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	must(t, err)
	defer other.Close()
	_, err = other.WriteToUDP(datagram(1, 0, 1, join(testSPS, testPPS, []byte{0, 0, 1, 0x65, 0x81})), v)
	must(t, err)
	for _, pkt := range [][]byte{datagram(9, 1, 2, testIDR[3:]), datagram(9, 0, 2, testIDR[:3]), datagram(10, 0, 1, []byte{0, 0, 1, 0x41, 2})} {
		_, err := f.video.WriteToUDP(pkt, v)
		must(t, err)
	}
	frames := make(chan sample, 4)
	done := make(chan error, 1)
	go func() {
		done <- s.Pump(context.Background(), func(k bool, data []byte) error { frames <- sample{k, data}; return nil })
	}()
	fr := waitFor(t, frames)
	if !fr.key || !bytes.Equal(fr.data, join(testSPS, testPPS, testIDR)) {
		t.Fatal("did not deliver expected registered-source IDR with SPS/PPS")
	}
	fr = waitFor(t, frames)
	if fr.key || !bytes.Equal(fr.data, []byte{0, 0, 1, 0x41, 2}) {
		t.Fatal("missing ordered delta")
	}
	must(t, f.ctl.Close())
	if waitFor(t, done) == nil {
		t.Fatal("native control disconnect was ignored")
	}
	s.Close()
	s.Close()
	if err := s.Input(proto.InputEvent{Type: proto.InMouseAbs}); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("input after close: %v", err)
	}
	for _, c := range []*net.UDPConn{s.video, s.audio} {
		if _, err := c.Write([]byte{0}); !errors.Is(err, net.ErrClosed) {
			t.Fatalf("media socket not closed: %v", err)
		}
	}
}

func TestPumpFailureAndCancellation(t *testing.T) {
	for _, name := range []string{"write-failed", "cancel", "unexpected-control", "oversize-peer-info", "stalled-write-with-control-loss"} {
		t.Run(name, func(t *testing.T) {
			f := loopbackDial(t)
			s, v := f.admit(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			called := make(chan struct{}, 1)
			release := make(chan struct{})
			var once bool
			defer func() {
				if !once {
					close(release)
				}
			}()
			sinkErr := errors.New("synthetic write failure")
			go func() {
				done <- s.Pump(ctx, func(bool, []byte) error {
					called <- struct{}{}
					if name == "stalled-write-with-control-loss" {
						<-release
					}
					return sinkErr
				})
			}()
			want := error(nil)
			switch name {
			case "cancel":
				message(t, f.ctl, proto.CtrlPeerInfo, proto.U32(40))
				cancel()
				want = context.Canceled
			case "unexpected-control":
				message(t, f.ctl, proto.CtrlTerminalData, nil)
				want = errProtocol
			case "oversize-peer-info":
				message(t, f.ctl, proto.CtrlPeerInfo, proto.U32(900000000))
				want = errProtocol
			default:
				_, err := f.video.WriteToUDP(datagram(1, 0, 1, testIDR), v)
				must(t, err)
				waitFor(t, called)
				want = sinkErr
				if name == "stalled-write-with-control-loss" {
					must(t, f.ctl.Close())
					waitFor(t, s.done)
					if err := s.RequestKeyframe(); !errors.Is(err, net.ErrClosed) {
						t.Fatal("input remains open while writer stalls")
					}
					select {
					case <-done:
						t.Fatal("Pump returned before callback exited")
					default:
					}
					once = true
					close(release)
					want = io.EOF
				}
			}
			if err := waitFor(t, done); !errors.Is(err, want) {
				t.Fatalf("cause=%v want=%v", err, want)
			}
			s.Close()
		})
	}
}
