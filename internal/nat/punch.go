package nat

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"
)

// This is a standalone UDP hole-punching probe, deliberately independent of
// ICE: it opens NAT bindings on a set of local sockets and confirms one with an
// echo before any media is sent. No desktop path calls this prototype.
const (
	punchMagic  = "OGVPUN1"
	punchTagLen = 8
	punchLen    = len(punchMagic) + punchTagLen + 1 + 8

	punchKindProbe = 0x01
	punchKindAck   = 0x02
)

var (
	// ErrPunchNoToken rejects a punch attempt that cannot be authenticated.
	ErrPunchNoToken = errors.New("hole punching requires a session token")
	// ErrPunchTimeout reports that no predicted path answered in time.
	ErrPunchTimeout = errors.New("hole punching found no direct path")
	errPunchPlan    = errors.New("hole punching needs a peer address and predicted ports")
)

// punchPacket is a datagram read from one particular probe socket.
type punchPacket struct {
	from netip.AddrPort
	data []byte
}

// PunchOptions describes one side of a predicted-port punch. Ports are the
// caller's prediction of the peer's next external mappings; this package never
// scans an unbounded range on its own.
type PunchOptions struct {
	Token     []byte
	Sockets   int
	RemoteIPs []netip.Addr
	Ports     []int
	Interval  time.Duration
	Timeout   time.Duration
	// ProbePayload is optional padding; it stays tiny on purpose.
	ProbePayload []byte
	// Listen opens one local socket. Nil uses an ephemeral UDP4 socket, and
	// tests substitute an isolated network so no real host is contacted.
	Listen func() (net.PacketConn, error)
	// Conns supplies sockets the caller already owns, so the punch opens its
	// bindings on the very sockets a transport will keep using afterwards.
	// Supply fresh sockets that support deadlines, with no competing readers
	// or existing deadlines. Punch stops its readers without closing borrowed
	// sockets on failure. After success the caller closes every socket when
	// the session ends; until then the readers still answer the peer's probes.
	Conns []net.PacketConn
	// RequireMutual accepts an acknowledgment only after this socket has seen
	// an authenticated probe from the same peer tuple. Without it one side can
	// report success while the other still cannot send back.
	RequireMutual bool
}

// PunchResult carries the socket and the tuple that actually answered, so a
// caller can keep using the mapped path instead of guessing afterwards.
type PunchResult struct {
	Local   netip.AddrPort
	Remote  netip.AddrPort
	RTT     time.Duration
	Probes  int
	Sockets int
	// Conn is the socket that received the authenticated echo. RTT keeps the
	// local timer granularity, which on Windows can read as zero.
	Conn net.PacketConn
	// Conns keeps every probe socket open, because the peer may still need
	// the mappings they created; the caller closes them with the session.
	Conns []net.PacketConn
	path  *punchedPath
}

// punchedPath keeps one socket, the acknowledged peer and its receive feed
// together, including when the public diagnostic fields are copied or edited.
type punchedPath struct {
	conn    net.PacketConn
	peer    netip.AddrPort
	packets <-chan punchPacket
	claimed atomic.Bool
}

func punchTag(token []byte) [punchTagLen]byte {
	mac := hmac.New(sha256.New, token)
	mac.Write([]byte("OpenGV hole punch / 1"))
	var tag [punchTagLen]byte
	copy(tag[:], mac.Sum(nil))
	return tag
}

func encodePunch(kind byte, tag [punchTagLen]byte, nonce [8]byte) []byte {
	out := make([]byte, 0, punchLen)
	out = append(out, punchMagic...)
	out = append(out, tag[:]...)
	out = append(out, kind)
	out = append(out, nonce[:]...)
	return out
}

func decodePunch(buffer []byte) (kind byte, tag [punchTagLen]byte, nonce [8]byte, ok bool) {
	if len(buffer) < punchLen || string(buffer[:len(punchMagic)]) != punchMagic {
		return 0, tag, nonce, false
	}
	offset := len(punchMagic)
	copy(tag[:], buffer[offset:offset+punchTagLen])
	offset += punchTagLen
	kind = buffer[offset]
	offset++
	copy(nonce[:], buffer[offset:offset+8])
	return kind, tag, nonce, true
}

// PredictPorts returns base+offset*stride for a bounded window around the
// observed mapping. Sequential NATs allocate inside a small window; random
// symmetric NATs simply will not answer, which the caller must report as such.
func PredictPorts(base, before, after, stride int) []int {
	if base <= 0 || base > math.MaxUint16 {
		return nil
	}
	if stride <= 0 {
		stride = 1
	}
	if before < 0 {
		before = 0
	}
	if after < 0 {
		after = 0
	}
	seen := make(map[int]struct{}, before+after+1)
	ports := make([]int, 0, before+after+1)
	add := func(port int) {
		if port < 1024 || port > math.MaxUint16 {
			return
		}
		if _, dup := seen[port]; dup {
			return
		}
		seen[port] = struct{}{}
		ports = append(ports, port)
	}
	for offset := 1; offset <= after; offset++ {
		add(base + offset*stride)
	}
	for offset := 1; offset <= before; offset++ {
		add(base - offset*stride)
	}
	return ports
}

func listenPunchSocket() (net.PacketConn, error) {
	return net.ListenPacket("udp4", "0.0.0.0:0")
}

// addrPortProvider is satisfied by *net.UDPAddr and by test transports that
// expose a netip address without pretending to be a socket.
type addrPortProvider interface {
	AddrPort() netip.AddrPort
}

func addrPortOf(address net.Addr) netip.AddrPort {
	switch value := address.(type) {
	case addrPortProvider:
		return value.AddrPort()
	case nil:
		return netip.AddrPort{}
	}
	if parsed, err := netip.ParseAddrPort(address.String()); err == nil {
		return parsed
	}
	return netip.AddrPort{}
}

// Punch opens the requested sockets, probes every predicted port until one
// authenticated echo arrives, and returns that verified tuple.
func Punch(ctx context.Context, options PunchOptions) (PunchResult, error) {
	if len(options.Token) == 0 {
		return PunchResult{}, ErrPunchNoToken
	}
	if err := ctx.Err(); err != nil {
		return PunchResult{}, err
	}
	if len(options.RemoteIPs) == 0 || len(options.Ports) == 0 {
		return PunchResult{}, errPunchPlan
	}
	handedOver := len(options.Conns) > 0
	count := options.Sockets
	if handedOver {
		count = len(options.Conns)
	}
	if count <= 0 {
		count = 1
	}
	interval := options.Interval
	if interval <= 0 {
		interval = 200 * time.Millisecond
	}
	timeout := options.Timeout
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	listen := options.Listen
	if listen == nil {
		listen = listenPunchSocket
	}
	payload := options.ProbePayload
	if len(payload) > 900 {
		payload = payload[:900]
	}
	tag := punchTag(options.Token)

	type answer struct {
		conn    net.PacketConn
		local   netip.AddrPort
		peer    netip.AddrPort
		rtt     time.Duration
		packets <-chan punchPacket
	}

	conns := make([]net.PacketConn, 0, count)
	// Caller-owned sockets stay open even when the punch fails, because the
	// session, not this call, decides when those bindings end.
	closeAll := func() {
		if !handedOver {
			for _, conn := range conns {
				_ = conn.Close()
			}
		}
	}
	if handedOver {
		conns = append(conns, options.Conns...)
	} else {
		for index := 0; index < count; index++ {
			conn, err := listen()
			if err != nil {
				closeAll()
				return PunchResult{}, fmt.Errorf("open punch socket: %w", err)
			}
			if conn == nil {
				closeAll()
				return PunchResult{}, errPunchPlan
			}
			conns = append(conns, conn)
		}
	}

	// Cap outstanding writes as well as the setup wait so the sender can
	// exit before the selected socket is handed off.
	until := time.Now().Add(timeout)
	if deadline, ok := ctx.Deadline(); ok && deadline.Before(until) {
		until = deadline
	}
	for index, conn := range conns {
		var err error
		if conn == nil {
			err = errPunchPlan
		} else {
			err = conn.SetWriteDeadline(until)
		}
		if err != nil {
			if handedOver {
				for _, touched := range conns[:index] {
					_ = touched.SetWriteDeadline(time.Time{})
				}
			}
			closeAll()
			return PunchResult{}, fmt.Errorf("prepare punch socket: %w", err)
		}
	}

	type pendingProbe struct {
		socket int
		peer   netip.AddrPort
		sent   time.Time
	}
	type peerObservation struct {
		socket int
		peer   netip.AddrPort
	}
	var pending sync.Map  // nonce -> pendingProbe
	var incoming sync.Map // peerObservation -> struct{}{}
	var probes atomic.Int64
	answers := make(chan answer, 1)
	var readers sync.WaitGroup
	stop := make(chan struct{})
	senderDone := make(chan struct{})
	stopReaders := make(chan struct{})
	var stopOnce sync.Once
	shutdown := func() { stopOnce.Do(func() { close(stop) }) }
	abort := func() {
		shutdown()
		close(stopReaders)
		if handedOver {
			for _, conn := range conns {
				_ = conn.SetDeadline(time.Now())
			}
		} else {
			closeAll()
		}
		<-senderDone
		readers.Wait()
		if handedOver {
			for _, conn := range conns {
				_ = conn.SetDeadline(time.Time{})
			}
		}
	}

	for index, conn := range conns {
		readers.Add(1)
		go func() {
			defer readers.Done()
			packets := make(chan punchPacket, 64)
			defer close(packets)
			// Read complete UDP datagrams: truncation could otherwise make a
			// long frame look valid or terminate the Windows socket reader.
			buffer := make([]byte, 1<<16)
			for {
				n, source, err := conn.ReadFrom(buffer)
				if err != nil {
					return
				}
				select {
				case <-stopReaders:
					return
				default:
				}
				kind, gotTag, nonce, ok := decodePunch(buffer[:n])
				if !ok || !hmac.Equal(gotTag[:], tag[:]) {
					if n >= directHeaderLen+directGCMOverhead && n <= directMaxDatagram &&
						string(buffer[:len(directMagic)]) == directMagic {
						select {
						case packets <- punchPacket{from: addrPortOf(source), data: append([]byte(nil), buffer[:n]...)}:
						default:
						}
					}
					continue
				}
				switch kind {
				case punchKindProbe:
					if options.RequireMutual {
						incoming.Store(peerObservation{socket: index, peer: addrPortOf(source)}, struct{}{})
					}
					_, _ = conn.WriteTo(encodePunch(punchKindAck, tag, nonce), source)
				case punchKindAck:
					value, found := pending.Load(nonce)
					if !found || value.(pendingProbe).socket != index {
						continue
					}
					peer := addrPortOf(source)
					if !peer.IsValid() || peer.Port() == 0 {
						continue
					}
					if options.RequireMutual {
						if value.(pendingProbe).peer != peer {
							continue
						}
						if _, seen := incoming.Load(peerObservation{socket: index, peer: peer}); !seen {
							continue
						}
					}
					if _, found = pending.LoadAndDelete(nonce); !found {
						continue
					}
					select {
					case answers <- answer{conn: conn, local: addrPortOf(conn.LocalAddr()), peer: peer, rtt: time.Since(value.(pendingProbe).sent), packets: packets}:
					default:
					}
					// Keep answering probes: the peer still needs these
					// mappings to verify its own side of the same punch.
				}
			}
		}()
	}

	go func() {
		defer close(senderDone)
		defer pending.Clear()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		preferredUntil := time.Time{}
		if options.RequireMutual {
			preferred := 250 * time.Millisecond
			if timeout/4 < preferred {
				preferred = timeout / 4
			}
			preferredUntil = time.Now().Add(preferred)
		}
		for {
			sockets, ports := conns, options.Ports
			if !preferredUntil.IsZero() && time.Now().Before(preferredUntil) {
				sockets, ports = conns[:1], options.Ports[:1]
			}
			for index, conn := range sockets {
				for _, address := range options.RemoteIPs {
					for _, port := range ports {
						select {
						case <-stop:
							return
						case <-ctx.Done():
							return
						default:
						}
						var nonce [8]byte
						if _, err := rand.Read(nonce[:]); err != nil {
							continue
						}
						pending.Store(nonce, pendingProbe{socket: index, peer: netip.AddrPortFrom(address, uint16(port)), sent: time.Now()})
						packet := encodePunch(punchKindProbe, tag, nonce)
						packet = append(packet, payload...)
						if _, err := conn.WriteTo(packet, net.UDPAddrFromAddrPort(netip.AddrPortFrom(address, uint16(port)))); err == nil {
							probes.Add(1)
						}
					}
				}
			}
			select {
			case <-stop:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()

	timer := time.NewTimer(time.Until(until))
	defer timer.Stop()

	select {
	case found := <-answers:
		shutdown()
		<-senderDone
		if err := ctx.Err(); err != nil {
			abort()
			return PunchResult{}, err
		}
		if !time.Now().Before(until) {
			abort()
			return PunchResult{}, ErrPunchTimeout
		}
		for _, conn := range conns {
			_ = conn.SetWriteDeadline(time.Time{})
		}
		return PunchResult{
			Local:   found.local,
			Remote:  found.peer,
			RTT:     found.rtt,
			Probes:  int(probes.Load()),
			Sockets: len(conns),
			Conn:    found.conn,
			Conns:   conns,
			path:    &punchedPath{conn: found.conn, peer: found.peer, packets: found.packets},
		}, nil
	case <-timer.C:
		abort()
		if err := ctx.Err(); err != nil {
			return PunchResult{}, err
		}
		return PunchResult{}, ErrPunchTimeout
	case <-ctx.Done():
		abort()
		return PunchResult{}, ctx.Err()
	}
}
