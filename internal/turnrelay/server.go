package turnrelay

import (
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/logging"
	"github.com/pion/turn/v5"
	"golang.org/x/time/rate"
)

// Stats contains only aggregate counters. No endpoints, usernames or keys.
type Stats struct {
	Accepting                                                               bool
	Active, Users, MaxAllocations, PerUser, PerIP, UserBPS, TotalBPS, IPBPS int
	ToPeerBytes, ToClientBytes, RateDrops, QuotaDenials, ControlDrops       uint64
}

type Server struct {
	cfg                                         Config
	secret                                      []byte
	enabled                                     func() bool
	publicIP, bind                              netip.Addr
	local                                       map[netip.Addr]bool
	engine                                      *turn.Server
	mu                                          sync.Mutex
	closed                                      bool
	clients                                     map[netip.AddrPort]*allocation
	ports                                       map[uint16]*allocation
	lastSweep                                   time.Time
	activeUsers                                 int
	starts                                      *rate.Limiter
	budgets                                     map[string]*budget
	total                                       *rate.Limiter
	sent, received, drops, denied, controlDrops atomic.Uint64
}

type budget struct {
	idle     time.Time
	count    int
	up, down *rate.Limiter
}

type allocation struct {
	net.PacketConn
	server         *Server
	client         netip.AddrPort
	name           string
	port           uint16
	end            time.Time
	limits, source *budget
	once           sync.Once
}

func Start(c Config, secret []byte, enabled func() bool) (*Server, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	if len(secret) < 32 || len(secret) > 512 {
		return nil, errors.New("内置 TURN 需要 32..512 字节的独立服务端密钥")
	}
	for _, v := range secret {
		if v < 33 || v > 126 {
			return nil, errors.New("TURN 密钥须为无空白的可打印 ASCII")
		}
	}
	addr := netip.MustParseAddrPort(c.Listen)
	s := &Server{
		cfg:      c,
		secret:   append([]byte(nil), secret...),
		enabled:  enabled,
		publicIP: netip.MustParseAddr(c.PublicIP),
		bind:     addr.Addr(),
		local:    make(map[netip.Addr]bool),
		clients:  make(map[netip.AddrPort]*allocation),
		ports:    make(map[uint16]*allocation),
		starts:   rate.NewLimiter(64, 128),
		budgets:  make(map[string]*budget),
		total:    bandwidth(c.TotalBPS),
	}
	interfaces, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	for _, a := range interfaces {
		if n, ok := a.(*net.IPNet); ok {
			ip, _ := netip.AddrFromSlice(n.IP)
			s.local[ip.Unmap()] = true
		}
	}
	socket, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(addr))
	if err != nil {
		return nil, fmt.Errorf("监听 TURN：%w", err)
	}
	// Do not emit library diagnostics containing usernames or client endpoints.
	logger := logging.NewDefaultLoggerFactory()
	logger.Writer = io.Discard
	front := &listener{PacketConn: socket, server: s, control: rate.NewLimiter(2000, 500)}
	s.engine, err = turn.NewServer(turn.ServerConfig{
		Realm: Realm, AuthHandler: s.auth, QuotaHandler: s.quota, LoggerFactory: logger, StrictAddressFamily: true,
		PacketConnConfigs: []turn.PacketConnConfig{{PacketConn: front, RelayAddressGenerator: s, PermissionHandler: s.permit}},
	})
	if err != nil {
		socket.Close()
		return nil, err
	}
	return s, nil
}

func (s *Server) Snapshot() Stats {
	accepting := s.enabled == nil || s.enabled()
	s.mu.Lock()
	defer s.mu.Unlock()
	return Stats{
		Accepting:      accepting && !s.closed,
		Active:         len(s.clients),
		Users:          s.activeUsers,
		MaxAllocations: s.cfg.MaxAllocations,
		PerUser:        s.cfg.PerUser,
		PerIP:          s.cfg.PerIP,
		UserBPS:        s.cfg.UserBPS,
		TotalBPS:       s.cfg.TotalBPS,
		IPBPS:          s.ipBPS(),
		ToPeerBytes:    s.sent.Load(),
		ToClientBytes:  s.received.Load(),
		RateDrops:      s.drops.Load(),
		QuotaDenials:   s.denied.Load(),
		ControlDrops:   s.controlDrops.Load(),
	}
}

func (s *Server) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	var active []*allocation
	for _, a := range s.clients {
		active = append(active, a)
	}
	s.mu.Unlock()
	err := s.engine.Close()
	for _, a := range active {
		_ = a.Close()
	}
	return err
}

func (s *Server) permit(_ net.Addr, ip net.IP) bool {
	a, ok := netip.AddrFromSlice(ip)
	return ok && s.permitIP(a.Unmap())
}

func (s *Server) permitIP(ip netip.Addr) bool {
	// The public address is allowed only for a pair of allocations on this
	// instance. The exact port is checked on each write, after TURN permissions.
	return ip == s.publicIP || !s.publicIP.IsLoopback() && public(ip) && !s.local[ip]
}

func (s *Server) available(client netip.AddrPort, user string) bool {
	u := s.budgets[user]
	ip := s.budgets[client.Addr().String()]
	return !s.closed && client.Addr().Is4() && client.Port() != 0 && user != "" && s.clients[client] == nil && len(s.clients) < s.cfg.MaxAllocations && (ip == nil || ip.count < s.cfg.PerIP) && (u == nil || u.count < s.cfg.PerUser)
}

func (s *Server) quota(id, realm string, src net.Addr) bool {
	_, name, _ := strings.Cut(id, "|")
	user, _ := principal(name)
	s.mu.Lock()
	ok := s.available(endpoint(src), user)
	s.mu.Unlock()
	if !ok {
		s.denied.Add(1)
	}
	return ok
}

// Refuse TCP, unowned reservations and requested ports outside our pool.
func (s *Server) Validate() error { return s.cfg.Validate() }

var errDenied = errors.New("unsupported or over-quota TURN allocation")

func (s *Server) AllocateListener(turn.AllocateListenerConfig) (net.Listener, net.Addr, error) {
	return nil, nil, errDenied
}

func (s *Server) AllocateConn(turn.AllocateConnConfig) (net.Conn, error) { return nil, errDenied }

func (s *Server) AllocatePacketConn(c turn.AllocateListenerConfig) (net.PacketConn, net.Addr, error) {
	source, name, _ := strings.Cut(c.UserID, "|")
	client, err := netip.ParseAddrPort(source)
	user, expiry := principal(name)
	if err != nil || c.Network != "udp4" || c.Realm != Realm || c.RequestedPort != 0 || expiry <= time.Now().Unix() {
		return nil, nil, errDenied
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.available(client, user) || !s.starts.Allow() {
		s.denied.Add(1)
		return nil, nil, errDenied
	}
	// Keep selection bounded even if a large configured range overlaps another service.
	size := s.cfg.MaxPort - s.cfg.MinPort + 1
	offset := rand.IntN(size)
	for i, tries := 0, 0; i < size && tries < 32; i++ {
		port := uint16(s.cfg.MinPort + (offset+i)%size)
		if s.ports[port] != nil {
			continue
		}
		tries++
		conn, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.AddrPortFrom(s.bind, port)))
		if err != nil {
			continue
		}
		end := time.Now().Add(8 * time.Hour)
		if strings.HasPrefix(user, "invite:") {
			end = time.Unix(expiry, 0)
		}
		if err = conn.SetReadDeadline(end); err != nil {
			conn.Close()
			return nil, nil, err
		}
		s.sweep(time.Now())
		b := s.acquire(user, s.cfg.UserBPS)
		if b.count == 1 {
			s.activeUsers++
		}
		source := s.acquire(client.Addr().String(), s.ipBPS())
		a := &allocation{
			PacketConn: conn,
			server:     s,
			client:     client,
			name:       name,
			port:       port,
			end:        end,
			limits:     b,
			source:     source,
		}
		s.clients[client], s.ports[port] = a, a
		return a, net.UDPAddrFromAddrPort(netip.AddrPortFrom(s.publicIP, port)), nil
	}
	return nil, nil, errors.New("no available UDP relay port")
}

func (s *Server) ipBPS() int { return min(s.cfg.TotalBPS, 3*s.cfg.UserBPS) }

// Under mu. Keep idle buckets past their refill time so rapid reconnects
// cannot reset a burst. The global allocation rate also bounds cache size.
func (s *Server) sweep(now time.Time) {
	if now.Sub(s.lastSweep) < time.Second {
		return
	}
	s.lastSweep = now
	for key, b := range s.budgets {
		if b.count == 0 && now.Sub(b.idle) >= time.Second {
			delete(s.budgets, key)
		}
	}
}

func (s *Server) acquire(key string, bps int) *budget {
	b := s.budgets[key]
	if b == nil {
		b = &budget{up: bandwidth(bps), down: bandwidth(bps)}
		s.budgets[key] = b
	}
	b.count++
	return b
}

func (a *allocation) Close() error {
	var err error
	a.once.Do(func() {
		s := a.server
		s.mu.Lock()
		defer s.mu.Unlock()
		err = a.PacketConn.Close()
		delete(s.clients, a.client)
		delete(s.ports, a.port)
		now := time.Now()
		for _, b := range []*budget{a.limits, a.source} {
			b.count--
			if b.count == 0 {
				b.idle = now
			}
		}
		if a.limits.count == 0 {
			s.activeUsers--
		}
	})
	return err
}

// Meter both *egress* legs. In particular, a datagram arriving on an open
// relay socket without a TURN permission cannot drain the client budget.
func (a *allocation) allow(now time.Time, limit, source *rate.Limiter, n int) bool {
	// Include UDP and IPv4 headers in the budget; never queue stale media.
	if !now.Before(a.end) || !limit.AllowN(now, n+28) || !source.AllowN(now, n+28) || !a.server.total.AllowN(now, n+28) {
		a.server.drops.Add(1)
		return false
	}
	return true
}

func (a *allocation) WriteTo(p []byte, addr net.Addr) (int, error) {
	s := a.server
	peer := endpoint(addr)
	if peer.Port() < 1024 || !s.permitIP(peer.Addr()) {
		return len(p), nil
	}
	if peer.Addr() == s.publicIP {
		s.mu.Lock()
		other := s.ports[peer.Port()]
		s.mu.Unlock()
		if other == nil || other == a {
			return len(p), nil
		}
	}
	if !a.allow(time.Now(), a.limits.up, a.source.up, len(p)) {
		return len(p), nil
	}
	n, err := a.PacketConn.WriteTo(p, addr)
	s.sent.Add(uint64(n))
	return n, err
}

// One Pion reader owns the fixed-size control admission table. Avoid a map
// keyed by arbitrary unauthenticated sender addresses.
type listener struct {
	net.PacketConn
	server  *Server
	control *rate.Limiter
	sources [1024]*rate.Limiter
}

func (l *listener) ReadFrom(p []byte) (int, net.Addr, error) {
	for {
		n, addr, err := l.PacketConn.ReadFrom(p)
		if err != nil {
			return n, addr, err
		}
		// ChannelData and Send indications carry media, not control requests.
		if n >= 4 && (p[0]&0xc0 == 0x40 || p[0] == 0 && p[1] == 0x16) {
			return n, addr, nil
		}
		ip := endpoint(addr).Addr()
		if !ip.Is4() {
			continue
		}
		x := ip.As4()
		idx := (int(x[0])*31 + int(x[1])*13 + int(x[2])*7 + int(x[3])) % len(l.sources)
		if l.sources[idx] == nil {
			l.sources[idx] = rate.NewLimiter(100, 100)
		}
		if l.sources[idx].Allow() && l.control.Allow() {
			return n, addr, nil
		}
		l.server.controlDrops.Add(1)
	}
}

func (l *listener) WriteTo(p []byte, addr net.Addr) (int, error) {
	// ChannelData or STUN Data indication, after Pion checked peer permission.
	media := len(p) >= 4 && (p[0]&0xc0 == 0x40 || p[0] == 0 && p[1] == 0x17)
	if !media {
		return l.PacketConn.WriteTo(p, addr)
	}
	s := l.server
	s.mu.Lock()
	a := s.clients[endpoint(addr)]
	s.mu.Unlock()
	if a == nil || !a.allow(time.Now(), a.limits.down, a.source.down, len(p)) {
		return len(p), nil
	}
	n, err := l.PacketConn.WriteTo(p, addr)
	s.received.Add(uint64(n))
	return n, err
}
