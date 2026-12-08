package lanlink

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net"
	"testing"
	"time"

	"opengv/internal/nat"
	"opengv/internal/proto"
)

func TestParseAddr(t *testing.T) {
	good := []struct{ in, want string }{
		{"192.168.1.5", "192.168.1.5:47000"},
		{" 192.168.1.5 ", "192.168.1.5:47000"},
		{"192.168.1.5:5000", "192.168.1.5:5000"},
		{"phone.local", "phone.local:47000"},
		{"[fe80::1]:47000", "[fe80::1]:47000"},
		{"fe80::1", "[fe80::1]:47000"},
	}
	for _, c := range good {
		got, err := ParseAddr(c.in)
		if err != nil || got != c.want {
			t.Fatalf("ParseAddr(%q) = %q, %v; want %q", c.in, got, err, c.want)
		}
	}
	bad := []string{"", "   ", "1.2.3.4:0", "1.2.3.4:70000", "1.2.3.4:abc", "a b", "http://x", "a:b:c", "1.2.3.4:5:6", "user@host"}
	for _, in := range bad {
		if got, err := ParseAddr(in); err == nil || !errors.Is(err, ErrUnreachable) {
			t.Fatalf("ParseAddr(%q) = %q, %v; want ErrUnreachable", in, got, err)
		}
	}
}

func newTestLink(t *testing.T, conn net.Conn) *Link {
	t.Helper()
	life, cancel := context.WithCancelCause(context.Background())
	l := &Link{ctrl: conn, ctx: life, cancel: cancel, done: make(chan struct{}), first: make(chan struct{})}
	t.Cleanup(l.Close)
	return l
}

func TestReadControlKeepsBlobPrefix(t *testing.T) {
	client, host := net.Pipe()
	l := newTestLink(t, client)
	peer := proto.Blob([]byte(`{"device":"phone"}`))
	clip := proto.Blob([]byte("剪贴板"))
	switched := make([]byte, proto.DisplaySwitchResultSize)
	switched[0] = 7
	go func() {
		defer host.Close()
		_ = proto.WriteMsg(host, proto.CtrlPong, nil)
		_ = proto.WriteMsg(host, proto.CtrlPeerInfo, peer)
		_ = proto.WriteMsg(host, proto.CtrlDisplaySwitched, switched)
		_ = proto.WriteMsg(host, proto.CtrlClipText, clip)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	want := []struct {
		typ  uint32
		body []byte
	}{
		{proto.CtrlPong, nil},
		{proto.CtrlPeerInfo, peer},
		{proto.CtrlDisplaySwitched, switched},
		{proto.CtrlClipText, clip},
	}
	for i, w := range want {
		m, err := l.ReadControl(ctx)
		if err != nil {
			t.Fatalf("message %d: %v", i, err)
		}
		if m.Type != w.typ || !bytes.Equal(m.Payload, w.body) {
			t.Fatalf("message %d = type %d len %d; want type %d len %d", i, m.Type, len(m.Payload), w.typ, len(w.body))
		}
	}
}

func TestReadControlRejectsUnknownType(t *testing.T) {
	client, host := net.Pipe()
	l := newTestLink(t, client)
	go func() {
		defer host.Close()
		frame := make([]byte, 8)
		binary.LittleEndian.PutUint32(frame, 999)
		_, _ = host.Write(frame)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := l.ReadControl(ctx); err == nil || !errors.Is(err, ErrIncompatible) {
		t.Fatalf("unknown type error = %v; want ErrIncompatible", err)
	}
	select {
	case <-l.Done():
	default:
		t.Fatal("link stayed open after a framing error")
	}
}

func TestCloseIsIdempotent(t *testing.T) {
	client, host := net.Pipe()
	defer host.Close()
	l := newTestLink(t, client)
	l.Close()
	l.Close()
	select {
	case <-l.Done():
	default:
		t.Fatal("Done did not close")
	}
	if _, err := l.ReadControl(context.Background()); !errors.Is(err, nat.ErrDesktopClosed) {
		t.Fatalf("read after close = %v; want the closed error", err)
	}
}

type hostScript struct {
	password string
	displays []proto.DisplayDesc
	codec    []byte
	frame    []byte
	authBad  bool
}

// startFakeHost runs the host half of the LAN handshake on loopback and returns
// the control endpoint.
func startFakeHost(t *testing.T, script hostScript) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	video, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("video socket: %v", err)
	}
	audio, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("audio socket: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close(); _ = video.Close(); _ = audio.Close() })
	info := proto.ServerInfo{
		VideoPort: uint32(video.LocalAddr().(*net.UDPAddr).Port),
		AudioPort: uint32(audio.LocalAddr().(*net.UDPAddr).Port),
		Width:     1920,
		Height:    1080,
		FPS:       60,
	}
	binding, err := proto.NewMediaBinding()
	if err != nil {
		t.Fatalf("binding: %v", err)
	}
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			_ = conn.SetDeadline(deadline)
			typ, err := proto.ReadType(conn)
			if err != nil {
				return
			}
			if typ != proto.CtrlHello {
				return
			}
			if _, err := proto.ReadN(conn, 4); err != nil {
				return
			}
			_ = proto.WriteMsg(conn, proto.CtrlAuthResult, proto.U32(proto.AuthRequired))
			typ, err = proto.ReadType(conn)
			if err != nil || typ != proto.CtrlAuthReq {
				return
			}
			body, err := proto.ReadBlob(conn, MaxPasswordLen)
			if err != nil {
				return
			}
			if script.authBad || string(body) != script.password {
				_ = proto.WriteMsg(conn, proto.CtrlAuthResult, proto.U32(proto.AuthBad))
				return
			}
			_ = proto.WriteMsg(conn, proto.CtrlAuthResult, proto.U32(proto.AuthOK))
			typ, err = proto.ReadType(conn)
			if err != nil || typ != proto.CtrlClientInfo {
				return
			}
			if _, err := proto.ReadBlob(conn, MaxIdentityLen); err != nil {
				return
			}
			_ = proto.WriteMsg(conn, proto.CtrlHostInfo, proto.Blob([]byte("测试机")))
			_ = proto.WriteMsg(conn, proto.CtrlDisplayList, proto.DisplayList(script.displays))
			if len(script.displays) == 0 {
				return
			}
			typ, err = proto.ReadType(conn)
			if err != nil || typ != proto.CtrlSelectDisplay {
				return
			}
			if _, err := proto.ReadN(conn, 4); err != nil {
				return
			}
			_ = proto.WriteMsg(conn, proto.CtrlServerInfo, info.Marshal())
			_ = proto.WriteMsg(conn, proto.CtrlMediaBinding, binding[:])
			_ = proto.WriteMsg(conn, proto.CtrlVideoCodecData, proto.Blob(script.codec))
			if script.frame == nil {
				return
			}
			buffer := make([]byte, 64)
			_ = video.SetReadDeadline(time.Now().Add(5 * time.Second))
			n, from, err := video.ReadFromUDP(buffer)
			if err != nil {
				return
			}
			if n < 1 || !binding.MatchesPunch(proto.PunchVideo, buffer[:n]) {
				t.Errorf("punch datagram did not match the binding: %d bytes", n)
				return
			}
			_, _ = video.WriteToUDP(script.frame, from)
			return
		}
	}()
	return ln.Addr().String()
}

func TestDialHandshakeAndMedia(t *testing.T) {
	frame := make([]byte, 10+6)
	binary.LittleEndian.PutUint16(frame, proto.VideoMagic)
	copy(frame[10:], "frame!")
	addr := startFakeHost(t, hostScript{
		password: "pw",
		displays: []proto.DisplayDesc{{ID: 1, Width: 1920, Height: 1080, Primary: 1, Name: "主屏"}},
		codec:    []byte{0, 0, 0, 1, 0x67},
		frame:    frame,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	link, err := Dial(ctx, Options{Addr: addr, Password: "pw", Identity: []byte(`{"device":"phone"}`)})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer link.Close()
	setup := link.Setup()
	if len(setup.Displays) != 1 || setup.Displays[0].Name != "主屏" || setup.DisplayIndex != 0 {
		t.Fatalf("setup displays = %+v index %d", setup.Displays, setup.DisplayIndex)
	}
	if setup.Server.Width != 1920 || setup.Server.FPS != 60 || setup.Server.VideoPort == 0 || setup.Server.AudioPort == 0 {
		t.Fatalf("setup server = %+v", setup.Server)
	}
	if !bytes.Equal(setup.CodecData, []byte{0, 0, 0, 1, 0x67}) {
		t.Fatalf("codec data = %v", setup.CodecData)
	}
	if link.PeerName() != "测试机" {
		t.Fatalf("peer name = %q", link.PeerName())
	}
	if !link.DirectOnly() || link.LocalCandidates().Host != 1 {
		t.Fatalf("candidates = %+v directOnly %v", link.LocalCandidates(), link.DirectOnly())
	}
	got, err := link.ReadVideoFragment(ctx)
	if err != nil {
		t.Fatalf("ReadVideoFragment: %v", err)
	}
	if !bytes.Equal(got, frame) {
		t.Fatalf("fragment = %v; want the raw datagram %v", got, frame)
	}
}

func TestDialWrapsPasswordFailure(t *testing.T) {
	addr := startFakeHost(t, hostScript{
		password: "right",
		displays: []proto.DisplayDesc{{ID: 1, Width: 1280, Height: 720, Primary: 1}},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := Dial(ctx, Options{Addr: addr, Password: "wrong"})
	if !errors.Is(err, ErrAuth) {
		t.Fatalf("Dial error = %v; want ErrAuth", err)
	}
}

func TestDialReportsMissingDisplay(t *testing.T) {
	addr := startFakeHost(t, hostScript{password: "pw"})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := Dial(ctx, Options{Addr: addr, Password: "pw"})
	if !errors.Is(err, ErrNoDisplay) || !errors.Is(err, ErrIncompatible) {
		t.Fatalf("Dial error = %v; want ErrNoDisplay wrapping ErrIncompatible", err)
	}
}
