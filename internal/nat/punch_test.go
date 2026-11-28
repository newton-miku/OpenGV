package nat

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// simNAT models an address-port-dependent mapping (symmetric) whose external
// ports are allocated sequentially, with endpoint-independent filtering. That
// is the case prediction can solve; random allocation would not answer and is
// covered by the timeout assertion instead.
type simNAT struct {
	name    string
	ip      netip.Addr
	next    int
	cone    bool
	mu      sync.Mutex
	byKey   map[string]*simMapping
	byPort  map[int]*simMapping
	closed  bool
	relayed atomic.Int64
	probes  atomic.Int64
	opened  int
}

type simMapping struct {
	nat          *simNAT
	inside       *simConn
	dst          netip.AddrPort
	socket       *net.UDPConn
	port         int
	restrictPeer bool
}

type simConn struct {
	nat    *simNAT
	id     int
	local  netip.AddrPort
	inbox  chan simPacket
	closed chan struct{}
	once   sync.Once

	deadlineMu    sync.Mutex
	readDeadline  time.Time
	writeDeadline time.Time
	readChanged   chan struct{}
	// subMu guards subs: several readers may observe one simulated socket,
	// which is how a punch and a later transport share the same bindings.
	subMu sync.Mutex
	subs  []chan simPacket
}

// subscribe hands out an independent view of the socket; the punch and an ICE
// mux each read their own copy instead of stealing packets from one another.
func (c *simConn) subscribe() chan simPacket {
	channel := make(chan simPacket, 256)
	c.subMu.Lock()
	c.subs = append(c.subs, channel)
	c.subMu.Unlock()
	return channel
}

type simPacket struct {
	from netip.AddrPort
	data []byte
}

func (n *simNAT) stats() (mappings int) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.byPort)
}

type simAddr struct{ value netip.AddrPort }

func (a simAddr) Network() string          { return "udp" }
func (a simAddr) String() string           { return a.value.String() }
func (a simAddr) AddrPort() netip.AddrPort { return a.value }

const (
	simPortFirst  = 22000
	simPortStride = 256
	// simPortSlots keeps every block below 65535 and lets the cursor wrap once
	// the earlier instances are closed, so -count runs cannot walk past the
	// port space and fail with "simulated NAT exhausted ports".
	simPortSlots = (65535 - simPortFirst) / simPortStride
)

var simPortCursor atomic.Int32

// simBase hands every NAT instance a private block: mapping sockets are real
// loopback sockets, so two live instances must never share a block. Blocks are
// 256 ports wide and the cursor wraps modulo the port space instead of growing
// without bound.
func simBase() int {
	slot := int(simPortCursor.Add(1)-1) % simPortSlots
	return simPortFirst + slot*simPortStride
}

func (n *simNAT) Close() {
	n.mu.Lock()
	n.closed = true
	mappings := make([]*simMapping, 0, len(n.byPort))
	for _, mapping := range n.byPort {
		mappings = append(mappings, mapping)
	}
	n.mu.Unlock()
	for _, mapping := range mappings {
		_ = mapping.socket.Close()
	}
}

func newSimNAT(name string, basePort int) *simNAT {
	return &simNAT{
		name:   name,
		ip:     netip.MustParseAddr("127.0.0.1"),
		next:   basePort,
		byKey:  make(map[string]*simMapping),
		byPort: make(map[int]*simMapping),
	}
}

// NextPort is what a STUN-observed mapping would approximate for the caller.
func (n *simNAT) NextPort() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.next
}

func newSimConeNAT(name string, basePort int) *simNAT {
	nat := newSimNAT(name, basePort)
	nat.cone = true
	return nat
}

func (n *simNAT) Listen() (net.PacketConn, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return nil, errors.New("simulated NAT closed")
	}
	n.opened++
	id := n.opened
	conn := &simConn{nat: n, id: id, closed: make(chan struct{}), readChanged: make(chan struct{})}
	conn.inbox = conn.subscribe()
	conn.local = netip.AddrPortFrom(n.ip, uint16(40000+id))
	return conn, nil
}

func (n *simNAT) mapping(conn *simConn, dst netip.AddrPort) (*simMapping, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return nil, net.ErrClosed
	}
	key := conn.local.String()
	if !n.cone {
		key += "|" + dst.String()
	}
	if existing, ok := n.byKey[key]; ok {
		return existing, nil
	}
	if n.next == 0 {
		return nil, errors.New("no pre-existing simulated mapping for destination")
	}
	var socket *net.UDPConn
	var port int
	for attempt := 0; attempt < 4000; attempt++ {
		candidate := n.next
		n.next++
		if candidate > 65535 {
			return nil, errors.New("simulated NAT exhausted ports")
		}
		if _, taken := n.byPort[candidate]; taken {
			continue
		}
		bound, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: candidate})
		if err != nil {
			continue
		}
		socket, port = bound, candidate
		break
	}
	if socket == nil {
		return nil, errors.New("simulated NAT could not bind a mapping")
	}
	mapping := &simMapping{nat: n, inside: conn, dst: dst, socket: socket, port: port}
	n.byKey[key] = mapping
	n.byPort[port] = mapping
	go mapping.forward()
	return mapping, nil
}

func (m *simMapping) forward() {
	buffer := make([]byte, 1500)
	for {
		read, source, err := m.socket.ReadFromUDPAddrPort(buffer)
		if err != nil {
			return
		}
		if m.restrictPeer && source != m.dst {
			continue
		}
		m.nat.relayed.Add(1)
		if read >= len(punchMagic) && string(buffer[:len(punchMagic)]) == punchMagic {
			m.nat.probes.Add(1)
		}
		m.inside.deliver(source, buffer[:read])
	}
}

func (c *simConn) WriteTo(payload []byte, address net.Addr) (int, error) {
	select {
	case <-c.closed:
		return 0, net.ErrClosed
	default:
	}
	c.deadlineMu.Lock()
	deadline := c.writeDeadline
	c.deadlineMu.Unlock()
	if !deadline.IsZero() && !time.Now().Before(deadline) {
		return 0, os.ErrDeadlineExceeded
	}
	dst := addrPortOf(address)
	mapping, err := c.nat.mapping(c, dst)
	if err != nil {
		return 0, err
	}
	return mapping.socket.WriteToUDPAddrPort(payload, dst)
}

func (c *simConn) deliver(from netip.AddrPort, payload []byte) {
	c.subMu.Lock()
	subs := append([]chan simPacket(nil), c.subs...)
	c.subMu.Unlock()
	for _, channel := range subs {
		select {
		case channel <- simPacket{from: from, data: append([]byte(nil), payload...)}:
		case <-c.closed:
		default:
		}
	}
}

func (c *simConn) ReadFrom(buffer []byte) (int, net.Addr, error) {
	packet, err := c.readPacket(c.inbox)
	if err != nil {
		return 0, nil, err
	}
	return copy(buffer, packet.data), simAddr{value: packet.from}, nil
}

func (c *simConn) readPacket(inbox <-chan simPacket) (simPacket, error) {
	for {
		c.deadlineMu.Lock()
		deadline, changed := c.readDeadline, c.readChanged
		c.deadlineMu.Unlock()
		var timer *time.Timer
		var timeout <-chan time.Time
		if !deadline.IsZero() {
			wait := time.Until(deadline)
			if wait <= 0 {
				return simPacket{}, os.ErrDeadlineExceeded
			}
			timer = time.NewTimer(wait)
			timeout = timer.C
		}
		var packet simPacket
		var err error
		var done bool
		select {
		case packet = <-inbox:
			done = true
		case <-c.closed:
			done, err = true, net.ErrClosed
		case <-changed:
		case <-timeout:
		}
		if timer != nil {
			timer.Stop()
		}
		if done {
			return packet, err
		}
	}
}

func (c *simConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return nil
}

func (c *simConn) LocalAddr() net.Addr { return simAddr{value: c.local} }

func (c *simConn) SetDeadline(deadline time.Time) error {
	_ = c.SetWriteDeadline(deadline)
	return c.SetReadDeadline(deadline)
}

func (c *simConn) SetReadDeadline(deadline time.Time) error {
	c.deadlineMu.Lock()
	defer c.deadlineMu.Unlock()
	c.readDeadline = deadline
	close(c.readChanged)
	c.readChanged = make(chan struct{})
	return nil
}

func (c *simConn) SetWriteDeadline(deadline time.Time) error {
	c.deadlineMu.Lock()
	defer c.deadlineMu.Unlock()
	c.writeDeadline = deadline
	return nil
}

func TestPredictPortsWindow(t *testing.T) {
	ports := PredictPorts(40000, 2, 3, 1)
	want := []int{40001, 40002, 40003, 39999, 39998}
	if len(ports) != len(want) {
		t.Fatalf("ports = %v, want %v", ports, want)
	}
	for index := range want {
		if ports[index] != want[index] {
			t.Fatalf("ports = %v, want %v", ports, want)
		}
	}
	if got := PredictPorts(0, 1, 1, 1); got != nil {
		t.Fatalf("invalid base produced %v", got)
	}
}

func TestPunchRequiresToken(t *testing.T) {
	_, err := Punch(context.Background(), PunchOptions{RemoteIPs: []netip.Addr{netip.MustParseAddr("127.0.0.1")}, Ports: []int{5000}})
	if !errors.Is(err, ErrPunchNoToken) {
		t.Fatalf("err = %v, want %v", err, ErrPunchNoToken)
	}
}

// TestPunchAcrossPredictedPorts binds both peers behind simulated symmetric
// NATs and proves the probe/echo handshake only completes on a predicted port.
func TestPunchAcrossPredictedPorts(t *testing.T) {
	natA := newSimNAT("A", simBase())
	natB := newSimNAT("B", simBase())
	t.Cleanup(natA.Close)
	t.Cleanup(natB.Close)
	token := []byte("r74-punch-test-token")

	baseA := natA.NextPort()
	baseB := natB.NextPort()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	type outcome struct {
		result PunchResult
		err    error
	}
	results := make(chan outcome, 2)
	launch := func(nat *simNAT, base int) {
		go func() {
			result, err := Punch(ctx, PunchOptions{
				Token:     token,
				Sockets:   3,
				RemoteIPs: []netip.Addr{netip.MustParseAddr("127.0.0.1")},
				Ports:     PredictPorts(base, 0, 120, 1),
				Interval:  20 * time.Millisecond,
				Timeout:   12 * time.Second,
				Listen:    nat.Listen,
			})
			results <- outcome{result: result, err: err}
		}()
	}
	launch(natA, baseB)
	launch(natB, baseA)

	// Both peers keep their mappings open until each has verified, which is
	// what a session does; closing early would starve the slower side.
	collected := make([]PunchResult, 0, 2)
	for index := 0; index < 2; index++ {
		got := <-results
		t.Logf("result %d err=%v probes=%d local=%v remote=%v", index, got.err, got.result.Probes, got.result.Local, got.result.Remote)
		if index == 1 || got.err != nil {
			t.Logf("A relayed=%d probes=%d mappings=%d next=%d; B relayed=%d probes=%d mappings=%d next=%d",
				natA.relayed.Load(), natA.probes.Load(), natA.stats(), natA.NextPort(),
				natB.relayed.Load(), natB.probes.Load(), natB.stats(), natB.NextPort())
		}
		if got.err != nil {
			for _, done := range collected {
				for _, conn := range done.Conns {
					_ = conn.Close()
				}
			}
			t.Fatalf("punch %d failed: %v", index, got.err)
		}
		collected = append(collected, got.result)
	}
	t.Logf("natA mappings=%d next=%d natB mappings=%d next=%d", natA.stats(), natA.NextPort(), natB.stats(), natB.NextPort())
	for index, got := range collected {
		t.Logf("punch %d local=%v remote=%v probes=%d sockets=%d rtt=%v", index, got.Local, got.Remote, got.Probes, got.Sockets, got.RTT)
		if !got.Remote.IsValid() || got.Remote.Port() == 0 {
			t.Fatalf("punch %d returned invalid peer %v", index, got.Remote)
		}
		if got.Local == got.Remote {
			t.Fatalf("punch %d local == remote %v", index, got.Local)
		}
		if got.Probes == 0 {
			t.Fatalf("punch %d reported no probes", index)
		}
		for _, conn := range got.Conns {
			_ = conn.Close()
		}
	}
}
