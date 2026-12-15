package nat

import (
	"bytes"
	"context"
	"encoding/binary"
	"net/netip"
	"sync"
	"testing"
	"time"

	"opengv/internal/proto"
)

// openDirectPeerPair punches a loopback path and wraps both ends in DirectPeer,
// which is the transport a punched desktop session uses after the switch.
func openDirectPeerPair(t *testing.T) (*DirectPeer, *DirectPeer) {
	t.Helper()
	natA, natB := newSimNAT("A", 0), newSimNAT("B", 0)
	t.Cleanup(natA.Close)
	t.Cleanup(natB.Close)
	connsA, connsB := openSimSockets(t, natA, 2), openSimSockets(t, natB, 2)
	outsideA, outsideB := listenDirectTestUDP(t), listenDirectTestUDP(t)
	addrA, addrB := addrPortOf(outsideA.LocalAddr()), addrPortOf(outsideB.LocalAddr())
	addFixedTestMapping(natA, connsA[1].inner, outsideA, addrB)
	addFixedTestMapping(natB, connsB[1].inner, outsideB, addrA)

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	type outcome struct {
		result PunchResult
		err    error
	}
	punch := func(conns []*udpAddrConn, peer netip.AddrPort) <-chan outcome {
		result := make(chan outcome, 1)
		go func() {
			path, err := Punch(ctx, PunchOptions{
				Token:     []byte("r79-direct-peer-fixture"),
				RemoteIPs: []netip.Addr{peer.Addr()},
				Ports:     []int{int(peer.Port())},
				Conns:     packetConns(conns),
				Interval:  25 * time.Millisecond,
				Timeout:   3 * time.Second,
			})
			result <- outcome{path, err}
		}()
		return result
	}
	aDone, bDone := punch(connsA, addrB), punch(connsB, addrA)
	a, b := <-aDone, <-bDone
	if a.err != nil || b.err != nil {
		t.Fatalf("punch: A=%v B=%v", a.err, b.err)
	}
	channelA, err := openDirectChannel(ctx, a.result, testDirectOptions(directController))
	if err != nil {
		t.Fatal(err)
	}
	channelB, err := openDirectChannel(ctx, b.result, testDirectOptions(directReceiver))
	if err != nil {
		t.Fatal(err)
	}
	controller := NewDirectPeer(channelA, true, a.result.Local, a.result.Remote)
	receiver := NewDirectPeer(channelB, false, b.result.Local, b.result.Remote)
	t.Cleanup(func() {
		controller.Close()
		receiver.Close()
	})
	return controller, receiver
}

func TestDirectPeerCarriesControlBothWays(t *testing.T) {
	controller, receiver := openDirectPeerPair(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	fromController := proto.Blob([]byte("controller clipboard"))
	if err := controller.WriteControl(ctx, proto.CtrlClipText, fromController); err != nil {
		t.Fatalf("controller write: %v", err)
	}
	m, err := receiver.ReadControl(ctx)
	if err != nil || m.Type != proto.CtrlClipText || !bytes.Equal(m.Payload, fromController) {
		t.Fatalf("receiver read type=%d payload=%d err=%v", m.Type, len(m.Payload), err)
	}

	fromReceiver := proto.Blob([]byte("dir output"))
	if err := receiver.WriteControl(ctx, proto.CtrlTerminalData, fromReceiver); err != nil {
		t.Fatalf("receiver write: %v", err)
	}
	m, err = controller.ReadControl(ctx)
	if err != nil || m.Type != proto.CtrlTerminalData || !bytes.Equal(m.Payload, fromReceiver) {
		t.Fatalf("controller read type=%d payload=%d err=%v", m.Type, len(m.Payload), err)
	}
}

func TestDirectPeerFragmentsLargeControlMessage(t *testing.T) {
	controller, receiver := openDirectPeerPair(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	body := proto.Blob(bytes.Repeat([]byte{'x'}, 4096))
	if len(body) <= maxDirectPayload-5 {
		t.Fatalf("fixture is only %d bytes, it would not be fragmented", len(body))
	}
	if err := controller.WriteControl(ctx, proto.CtrlClipText, body); err != nil {
		t.Fatalf("fragmented write: %v", err)
	}
	m, err := receiver.ReadControl(ctx)
	if err != nil || m.Type != proto.CtrlClipText || !bytes.Equal(m.Payload, body) {
		t.Fatalf("fragmented read type=%d size=%d err=%v", m.Type, len(m.Payload), err)
	}
}

func TestDirectPeerRejectsWrongDirectionAndOversize(t *testing.T) {
	controller, receiver := openDirectPeerPair(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	if err := receiver.WriteControl(ctx, proto.CtrlSAS, make([]byte, 4)); err != errDesktopMessage {
		t.Fatalf("receiver writing a controller-only message: %v", err)
	}
	if err := controller.WriteControl(ctx, proto.CtrlPing, []byte{1}); err != errDesktopMessage {
		t.Fatalf("malformed controller message: %v", err)
	}
	huge := make([]byte, directControlMax+4)
	binary.LittleEndian.PutUint32(huge, directControlMax)
	if err := controller.WriteControl(ctx, proto.CtrlClipText, huge); err != ErrDirectMessageTooLarge {
		t.Fatalf("oversized control message: %v", err)
	}
	if err := receiver.WriteVideoFrame(ctx, 1, nil); err != errDesktopMessage {
		t.Fatalf("empty video frame: %v", err)
	}
	if err := controller.WriteVideoFrame(ctx, 1, []byte{1}); err != errDesktopMessage {
		t.Fatalf("controller writing video: %v", err)
	}
}

func TestDirectPeerEmptyControl(t *testing.T) {
	controller, receiver := openDirectPeerPair(t)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	for _, tt := range []struct {
		from, to *DirectPeer
		typ      uint32
	}{
		{controller, receiver, proto.CtrlPing},
		{receiver, controller, proto.CtrlPong},
		{controller, receiver, proto.CtrlKeyframe},
	} {
		if err := tt.to.WriteControl(ctx, tt.typ, nil); err != errDesktopMessage {
			t.Fatalf("wrong direction for %d: %v", tt.typ, err)
		}
		if err := tt.from.WriteControl(ctx, tt.typ, nil); err != nil {
			t.Fatal(err)
		}
		m, err := tt.to.ReadControl(ctx)
		if err != nil || m.Type != tt.typ || len(m.Payload) != 0 {
			t.Fatalf("control %d: %+v %v", tt.typ, m, err)
		}
	}
}

func TestDirectPeerOverflowReleasesChannel(t *testing.T) {
	_, receiver := openDirectPeerPair(t)
	head := binary.LittleEndian.AppendUint32(nil, proto.CtrlPing)
	for i := 0; i <= cap(receiver.messages); i++ {
		receiver.deliver(head, nil)
	}
	receiver.Close()
	select {
	case <-receiver.ch.done:
	default:
		t.Fatal("control overflow left the underlying channel running")
	}
}

func TestDirectPeerCarriesVideoFragmentsAndAudio(t *testing.T) {
	controller, receiver := openDirectPeerPair(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	frame := bytes.Repeat([]byte{0x5A}, 2500)
	if err := receiver.WriteVideoFrame(ctx, 7, frame); err != nil {
		t.Fatalf("video write: %v", err)
	}
	var whole []byte
	count := 0
	for {
		fragment, err := controller.ReadVideoFragment(ctx)
		if err != nil {
			t.Fatalf("video read: %v", err)
		}
		if binary.LittleEndian.Uint16(fragment) != proto.VideoMagic {
			t.Fatalf("video magic = %#x", binary.LittleEndian.Uint16(fragment))
		}
		total := int(binary.LittleEndian.Uint16(fragment[6:]))
		index := int(binary.LittleEndian.Uint16(fragment[4:]))
		size := int(binary.LittleEndian.Uint16(fragment[8:]))
		if index != count || total != (len(frame)+desktopChunk-1)/desktopChunk {
			t.Fatalf("fragment index=%d total=%d want index=%d total=%d", index, total, count, (len(frame)+desktopChunk-1)/desktopChunk)
		}
		whole = append(whole, fragment[10:10+size]...)
		count++
		if count == total {
			break
		}
	}
	if !bytes.Equal(whole, frame) {
		t.Fatalf("reassembled frame size=%d, want %d", len(whole), len(frame))
	}

	packet := make([]byte, 6+40)
	binary.LittleEndian.PutUint16(packet, proto.AudioMagic)
	binary.LittleEndian.PutUint16(packet[2:], 9)
	binary.LittleEndian.PutUint16(packet[4:], 40)
	if err := receiver.WriteAudioPacket(ctx, packet); err != nil {
		t.Fatalf("audio write: %v", err)
	}
	got, err := controller.ReadAudioPacket(ctx)
	if err != nil || !bytes.Equal(got, packet) {
		t.Fatalf("audio read size=%d err=%v", len(got), err)
	}
}

func TestDirectPeerRouteReportsPunchedTuple(t *testing.T) {
	controller, receiver := openDirectPeerPair(t)
	route, err := controller.Route()
	if err != nil {
		t.Fatalf("route: %v", err)
	}
	if route.Route != "direct" || route.LocalCandidate != "srflx" || route.RemoteCandidate != "prflx" {
		t.Fatalf("route = %+v", route)
	}
	if route.AddressFamily != "IPv4" {
		t.Fatalf("address family = %q", route.AddressFamily)
	}
	if !controller.DirectOnly() {
		t.Fatal("direct peer claims a relay path")
	}
	candidates := receiver.LocalCandidates()
	if candidates.ServerReflexive != 1 || candidates.PeerReflexive != 1 || candidates.IPv4 != 1 {
		t.Fatalf("candidates = %+v", candidates)
	}
}

// stubLink is a DesktopLink with no transport, used to prove SwitchLink moves
// readers and writers onto the replacement without restarting the session.
type stubLink struct {
	mu     sync.Mutex
	inbox  chan DesktopMessage
	closed chan struct{}
	once   sync.Once
	writes []uint32
}

func newStubLink() *stubLink {
	return &stubLink{inbox: make(chan DesktopMessage, 8), closed: make(chan struct{})}
}

func (s *stubLink) push(m DesktopMessage) { s.inbox <- m }

func (s *stubLink) WriteControl(ctx context.Context, typ uint32, body []byte) error {
	s.mu.Lock()
	s.writes = append(s.writes, typ)
	s.mu.Unlock()
	return nil
}

func (s *stubLink) ReadControl(ctx context.Context) (DesktopMessage, error) {
	select {
	case m := <-s.inbox:
		return m, nil
	case <-ctx.Done():
		return DesktopMessage{}, ctx.Err()
	case <-s.closed:
		return DesktopMessage{}, ErrDesktopClosed
	}
}

func (s *stubLink) WriteVideoFrame(ctx context.Context, id uint16, frame []byte) error { return nil }

func (s *stubLink) ReadVideoFragment(ctx context.Context) ([]byte, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func (s *stubLink) WriteAudioPacket(ctx context.Context, b []byte) error { return nil }

func (s *stubLink) ReadAudioPacket(ctx context.Context) ([]byte, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func (s *stubLink) Route() (ProbeResult, error) { return ProbeResult{Route: "ice"}, nil }

func (s *stubLink) LocalCandidates() LocalCandidateSet { return LocalCandidateSet{} }

func (s *stubLink) DirectOnly() bool { return false }

func (s *stubLink) Done() <-chan struct{} { return s.closed }

func (s *stubLink) Close() { s.once.Do(func() { close(s.closed) }) }

func (s *stubLink) sent() []uint32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]uint32(nil), s.writes...)
}

func TestSwitchLinkMovesSessionOntoReplacement(t *testing.T) {
	ice, punched := newStubLink(), newStubLink()
	link := NewSwitchLink(ice, false)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	defer link.Close()

	ice.push(DesktopMessage{Type: proto.CtrlHostInfo, Payload: []byte("ice")})
	m, err := link.ReadControl(ctx)
	if err != nil || m.Type != proto.CtrlHostInfo || string(m.Payload) != "ice" {
		t.Fatalf("ice read type=%d payload=%q err=%v", m.Type, m.Payload, err)
	}

	if err := link.Swap(punched); err != nil {
		t.Fatalf("swap: %v", err)
	}
	if link.Swaps() != 1 {
		t.Fatalf("swaps = %d", link.Swaps())
	}
	select {
	case <-ice.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("replaced transport was not closed")
	}

	punched.push(DesktopMessage{Type: proto.CtrlDisplayList, Payload: []byte("punched")})
	m, err = link.ReadControl(ctx)
	if err != nil || m.Type != proto.CtrlDisplayList || string(m.Payload) != "punched" {
		t.Fatalf("punched read type=%d payload=%q err=%v", m.Type, m.Payload, err)
	}

	if err := link.WriteControl(ctx, proto.CtrlKeyframe, nil); err != nil {
		t.Fatalf("write after swap: %v", err)
	}
	if sent := punched.sent(); len(sent) != 1 || sent[0] != proto.CtrlKeyframe {
		t.Fatalf("punched transport saw %v", sent)
	}
	if sent := ice.sent(); len(sent) != 0 {
		t.Fatalf("replaced transport saw %v", sent)
	}

	link.Close()
	if _, err := link.ReadControl(ctx); err != ErrDesktopClosed {
		t.Fatalf("read after close: %v", err)
	}
	select {
	case <-punched.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("close did not release the current transport")
	}
}

func TestSwitchLinkFailureOwnsCleanup(t *testing.T) {
	old, next, late := newStubLink(), newStubLink(), newStubLink()
	link := NewSwitchLink(old, true)
	defer link.Close()
	if err := link.Swap(next); err != nil {
		t.Fatal(err)
	}
	link.lost(old)
	if link.current() != next || link.check() != nil {
		t.Fatal("retired transport terminated the replacement")
	}
	link.lost(next)
	link.Close()
	if err := link.WriteControl(t.Context(), proto.CtrlPing, nil); err != ErrDesktopClosed {
		t.Fatalf("write after loss: %v", err)
	}
	if err := link.Swap(late); err != ErrDesktopClosed {
		t.Fatalf("swap after loss: %v", err)
	}
	for _, l := range []*stubLink{next, late} {
		select {
		case <-l.Done():
		default:
			t.Fatal("underlying transport leaked after pump failure")
		}
	}
}

func TestPacedDirectFrame(t *testing.T) {
	if videoSpread(2500, 60000, 144) != 0 {
		t.Fatal("small frame delayed")
	}
	for _, fps := range []int32{60, 144, 240} {
		d := videoSpread(65536, 60000, fps)
		if d <= 0 || d > 2*time.Millisecond || d > time.Second/time.Duration(fps)/4 {
			t.Fatal(fps, d)
		}
	}
	controller, receiver := openDirectPeerPair(t)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	frame := bytes.Repeat([]byte{0x6b}, 40000)
	if err := WriteProfileVideo(receiver, ctx, 9, frame, 60000, 144); err != nil {
		t.Fatal(err)
	}
	var got []byte
	for len(got) < len(frame) {
		b, err := controller.ReadVideoFragment(ctx)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, b[10:]...)
	}
	if !bytes.Equal(frame, got) {
		t.Fatal("paced payload changed")
	}
}
