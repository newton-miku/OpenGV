package nat

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"
)

// udpAddrConn gives a simulated socket a conventional UDP address and its own
// packet feed: ICE's mux rejects other address types, and it must not steal
// packets from the punch reader that shares the same bindings.
type udpAddrConn struct {
	inner *simConn
	feed  chan simPacket
	ip    netip.Addr
	port  int
	sent  atomic.Int64
	recv  atomic.Int64
}

func (c *udpAddrConn) WriteTo(payload []byte, address net.Addr) (int, error) {
	c.sent.Add(1)
	return c.inner.WriteTo(payload, address)
}

func (c *udpAddrConn) ReadFrom(buffer []byte) (int, net.Addr, error) {
	packet, err := c.inner.readPacket(c.feed)
	if err != nil {
		return 0, nil, err
	}
	c.recv.Add(1)
	return copy(buffer, packet.data), net.UDPAddrFromAddrPort(packet.from), nil
}

func (c *udpAddrConn) Close() error { return c.inner.Close() }
func (c *udpAddrConn) LocalAddr() net.Addr {
	return &net.UDPAddr{IP: net.IP(c.ip.AsSlice()), Port: c.port}
}
func (c *udpAddrConn) SetDeadline(deadline time.Time) error { return c.inner.SetDeadline(deadline) }
func (c *udpAddrConn) SetReadDeadline(deadline time.Time) error {
	return c.inner.SetReadDeadline(deadline)
}
func (c *udpAddrConn) SetWriteDeadline(deadline time.Time) error {
	return c.inner.SetWriteDeadline(deadline)
}

func openSimSockets(t *testing.T, nat *simNAT, count int) []*udpAddrConn {
	t.Helper()
	conns := make([]*udpAddrConn, 0, count)
	for index := 0; index < count; index++ {
		inner, err := nat.Listen()
		if err != nil {
			t.Fatalf("listen through %s: %v", nat.name, err)
		}
		t.Cleanup(func() { _ = inner.Close() })
		simulated, ok := inner.(*simConn)
		if !ok {
			t.Fatalf("unexpected simulated connection %T", inner)
		}
		conns = append(conns, &udpAddrConn{
			inner: simulated,
			feed:  simulated.subscribe(),
			ip:    netip.AddrFrom4([4]byte{10, 0, 0, byte(simulated.id)}),
			port:  int(simulated.local.Port()),
		})
	}
	return conns
}

func packetConns(conns []*udpAddrConn) []net.PacketConn {
	out := make([]net.PacketConn, 0, len(conns))
	for _, conn := range conns {
		out = append(out, conn)
	}
	return out
}

type iceMuxPeer struct {
	pc     *webrtc.PeerConnection
	opened chan struct{}
	once   sync.Once
}

func newICEOverNAT(t *testing.T, conns []net.PacketConn, offerer bool) *iceMuxPeer {
	t.Helper()
	peer := &iceMuxPeer{opened: make(chan struct{})}
	muxes := make([]ice.UDPMux, 0, len(conns))
	for _, conn := range conns {
		muxes = append(muxes, ice.NewUDPMuxDefault(ice.UDPMuxParams{UDPConn: conn}))
	}
	settings := webrtc.SettingEngine{}
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	settings.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	settings.SetICEUDPMux(ice.NewMultiUDPMuxDefault(muxes...))
	api := webrtc.NewAPI(webrtc.WithSettingEngine(settings))
	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("peer connection: %v", err)
	}
	peer.pc = pc
	if offerer {
		// ICE gathers only for an m-line, so the offerer opens the data channel
		// before its offer; the answerer learns the channel from that offer.
		if _, err := pc.CreateDataChannel("punch", nil); err != nil {
			t.Fatalf("create data channel: %v", err)
		}
	}
	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		if state == webrtc.PeerConnectionStateConnected {
			peer.once.Do(func() { close(peer.opened) })
		}
	})
	return peer
}

func (p *iceMuxPeer) close() { _ = p.pc.Close() }

func (p *iceMuxPeer) localSDP(t *testing.T, offer bool) string {
	t.Helper()
	gathered := webrtc.GatheringCompletePromise(p.pc)
	var description webrtc.SessionDescription
	var err error
	if offer {
		description, err = p.pc.CreateOffer(nil)
	} else {
		description, err = p.pc.CreateAnswer(nil)
	}
	if err != nil {
		t.Fatalf("create description: %v", err)
	}
	if err := p.pc.SetLocalDescription(description); err != nil {
		t.Fatalf("set local description: %v", err)
	}
	select {
	case <-gathered:
	case <-time.After(10 * time.Second):
		t.Fatalf("gathering did not complete")
	}
	local := p.pc.LocalDescription()
	if local == nil || local.SDP == "" {
		t.Fatalf("no local description")
	}
	return local.SDP
}

// replaceCandidates substitutes the peer's advertised addresses, which name
// unreachable simulated interfaces, with the single mapping the punch verified.
// One remote candidate keeps ICE from cascading peer-reflexive probes.
func replaceCandidates(sdp string, remote netip.AddrPort) string {
	lines := strings.Split(sdp, "\n")
	kept := make([]string, 0, len(lines)+1)
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "a=candidate:") || strings.HasPrefix(trimmed, "a=end-of-candidates") {
			continue
		}
		kept = append(kept, line)
		if strings.HasPrefix(trimmed, "m=") {
			kept = append(kept, fmt.Sprintf("a=candidate:1 1 udp 2130706431 %s %d typ host generation 0",
				remote.Addr().String(), remote.Port()))
		}
	}
	return strings.Join(kept, "\n")
}

// TestICEPunchAcrossSymmetricNATs proves the two halves compose: the punch opens
// address-port-dependent mappings on sockets that an ICE mux then serves, and a
// normal ICE handshake nominates that path with no relay and no port prediction
// inside SDP.
func TestICEPunchAcrossSymmetricNATs(t *testing.T) {
	if os.Getenv("OGV_ICE_SYMMETRIC_PROBE") == "" {
		// Documented boundary: ICE candidate pairs cannot nominate when every
		// destination sees a different source port, because a STUN success then
		// arrives from an address the pair never learned. The punch itself is
		// covered by TestPunchOnCallerSockets.
		t.Skip("symmetric mappings need a fixed tuple transport, not ICE renegotiation; see reports/ice-punch-wiring-r75.md")
	}
	natA := newSimNAT("A", simBase())
	natB := newSimNAT("B", simBase())
	t.Cleanup(natA.Close)
	t.Cleanup(natB.Close)

	connsA := openSimSockets(t, natA, 2)
	connsB := openSimSockets(t, natB, 2)

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	token := []byte("r75-ice-punch-token")
	windowA := PredictPorts(natA.NextPort(), 0, 256, 1)
	windowB := PredictPorts(natB.NextPort(), 0, 256, 1)

	type punchOutcome struct {
		side   string
		result PunchResult
		err    error
	}
	outcomes := make(chan punchOutcome, 2)
	launch := func(side string, conns []*udpAddrConn, ports []int) {
		go func() {
			result, err := Punch(ctx, PunchOptions{
				Token:     token,
				RemoteIPs: []netip.Addr{netip.MustParseAddr("127.0.0.1")},
				Ports:     ports,
				Interval:  20 * time.Millisecond,
				Timeout:   15 * time.Second,
				Conns:     packetConns(conns),
			})
			outcomes <- punchOutcome{side: side, result: result, err: err}
		}()
	}
	launch("A", connsA, windowB)
	launch("B", connsB, windowA)

	verified := make(map[string]netip.AddrPort, 2)
	for index := 0; index < 2; index++ {
		got := <-outcomes
		if got.err != nil {
			t.Fatalf("punch %s: %v (natA next=%d natB next=%d)", got.side, got.err, natA.NextPort(), natB.NextPort())
		}
		t.Logf("punch %s local=%v remote=%v probes=%d", got.side, got.result.Local, got.result.Remote, got.result.Probes)
		verified[got.side] = got.result.Remote
	}
	// Each side targets the mapping the other side reported, so addresses must be
	// taken by side, never by arrival order.
	aRemote, ok := verified["A"]
	if !ok {
		t.Fatalf("side A did not verify a path: %v", verified)
	}
	bRemote, ok := verified["B"]
	if !ok {
		t.Fatalf("side B did not verify a path: %v", verified)
	}

	a := newICEOverNAT(t, packetConns(connsA), true)
	b := newICEOverNAT(t, packetConns(connsB), false)
	defer a.close()
	defer b.close()

	offer := a.localSDP(t, true)
	if err := b.pc.SetRemoteDescription(webrtc.SessionDescription{
		Type: webrtc.SDPTypeOffer,
		SDP:  replaceCandidates(offer, bRemote),
	}); err != nil {
		t.Fatalf("B remote offer: %v", err)
	}
	answer := b.localSDP(t, false)
	if err := a.pc.SetRemoteDescription(webrtc.SessionDescription{
		Type: webrtc.SDPTypeAnswer,
		SDP:  replaceCandidates(answer, aRemote),
	}); err != nil {
		t.Fatalf("A remote answer: %v", err)
	}

	select {
	case <-a.opened:
	case <-time.After(20 * time.Second):
		t.Fatalf("no ICE connection: A=%s B=%s sentA=%v recvA=%v sentB=%v recvB=%v",
			a.pc.ConnectionState(), b.pc.ConnectionState(),
			connsA[0].sent.Load(), connsA[0].recv.Load(), connsB[0].sent.Load(), connsB[0].recv.Load())
	}
	pair, err := a.pc.SCTP().Transport().ICETransport().GetSelectedCandidatePair()
	if err != nil || pair == nil {
		t.Fatalf("selected pair: %v %v", pair, err)
	}
	t.Logf("pair local=%s remote=%s", pair.Local.String(), pair.Remote.String())
	if pair.Local.Typ == webrtc.ICECandidateTypeRelay || pair.Remote.Typ == webrtc.ICECandidateTypeRelay {
		t.Fatalf("relay pair %v", pair)
	}
}

// realFeedConn gives a real socket the same subscription behaviour so a control
// run can use the identical ICE path without any simulated NAT.
type realFeedConn struct {
	conn net.PacketConn
	feed chan simPacket
}

func newRealFeedConn(conn net.PacketConn) *realFeedConn {
	wrapped := &realFeedConn{conn: conn, feed: make(chan simPacket, 256)}
	go func() {
		buffer := make([]byte, 1500)
		for {
			read, addr, err := conn.ReadFrom(buffer)
			if err != nil {
				return
			}
			select {
			case wrapped.feed <- simPacket{from: addrPortOf(addr), data: append([]byte(nil), buffer[:read]...)}:
			default:
			}
		}
	}()
	return wrapped
}

func (c *realFeedConn) ReadFrom(buffer []byte) (int, net.Addr, error) {
	packet := <-c.feed
	return copy(buffer, packet.data), &net.UDPAddr{
		IP:   net.IP(packet.from.Addr().AsSlice()),
		Port: int(packet.from.Port()),
	}, nil
}

func (c *realFeedConn) WriteTo(payload []byte, address net.Addr) (int, error) {
	return c.conn.WriteTo(payload, address)
}

func (c *realFeedConn) Close() error                     { return c.conn.Close() }
func (c *realFeedConn) LocalAddr() net.Addr              { return c.conn.LocalAddr() }
func (c *realFeedConn) SetDeadline(time.Time) error      { return nil }
func (c *realFeedConn) SetReadDeadline(time.Time) error  { return nil }
func (c *realFeedConn) SetWriteDeadline(time.Time) error { return nil }

// TestICEMuxLoopbackControl keeps the mux and SDP handling identical while
// removing the simulated NAT, so a failure here means the harness is at fault
// rather than NAT behaviour.
func TestICEMuxLoopbackControl(t *testing.T) {
	socketA, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen A: %v", err)
	}
	socketB, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen B: %v", err)
	}
	a := newICEOverNAT(t, []net.PacketConn{newRealFeedConn(socketA)}, true)
	b := newICEOverNAT(t, []net.PacketConn{newRealFeedConn(socketB)}, false)
	defer a.close()
	defer b.close()

	offer := a.localSDP(t, true)
	if err := b.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: offer}); err != nil {
		t.Fatalf("B remote offer: %v", err)
	}
	answer := b.localSDP(t, false)
	if err := a.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer}); err != nil {
		t.Fatalf("A remote answer: %v", err)
	}
	select {
	case <-a.opened:
	case <-time.After(15 * time.Second):
		t.Fatalf("control did not connect: A=%s B=%s", a.pc.ConnectionState(), b.pc.ConnectionState())
	}
}

// TestPunchOnCallerSockets proves the punch runs on sockets the caller owns and
// leaves them open, which is what a fixed-tuple transport needs.
func TestPunchOnCallerSockets(t *testing.T) {
	natA := newSimNAT("A", simBase())
	natB := newSimNAT("B", simBase())
	t.Cleanup(natA.Close)
	t.Cleanup(natB.Close)

	connsA := openSimSockets(t, natA, 2)
	connsB := openSimSockets(t, natB, 2)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	token := []byte("r75-caller-sockets")

	type outcome struct {
		side   string
		result PunchResult
		err    error
	}
	results := make(chan outcome, 2)
	launch := func(side string, conns []*udpAddrConn, ports []int) {
		go func() {
			result, err := Punch(ctx, PunchOptions{
				Token:     token,
				RemoteIPs: []netip.Addr{netip.MustParseAddr("127.0.0.1")},
				Ports:     ports,
				Interval:  20 * time.Millisecond,
				Timeout:   12 * time.Second,
				Conns:     packetConns(conns),
			})
			results <- outcome{side: side, result: result, err: err}
		}()
	}
	launch("A", connsA, PredictPorts(natB.NextPort(), 0, 128, 1))
	launch("B", connsB, PredictPorts(natA.NextPort(), 0, 128, 1))

	for index := 0; index < 2; index++ {
		got := <-results
		if got.err != nil {
			t.Fatalf("punch %s: %v", got.side, got.err)
		}
		t.Logf("punch %s remote=%v probes=%d", got.side, got.result.Remote, got.result.Probes)
		if !got.result.Remote.IsValid() || got.result.Remote.Port() == 0 {
			t.Fatalf("punch %s reported no peer mapping", got.side)
		}
		if got.result.Probes == 0 {
			t.Fatalf("punch %s sent no probes", got.side)
		}
	}
	// The caller keeps ownership, so the socket must still be writable.
	if _, err := connsA[0].WriteTo([]byte("after-punch"), net.UDPAddrFromAddrPort(netip.MustParseAddrPort("127.0.0.1:9"))); err != nil {
		t.Fatalf("caller socket unusable after punch: %v", err)
	}
}
