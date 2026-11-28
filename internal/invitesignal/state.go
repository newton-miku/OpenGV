package invitesignal

import (
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

type role byte

const (
	host role = iota + 1
	viewer
)

type phase byte

const (
	invited phase = iota + 1
	awaitingApproval
	awaitingOffer
	awaitingAnswer
	active
)

const (
	firstFrameTTL   = 5 * time.Second
	sendTimeout     = 2 * time.Second
	sourceRetention = time.Minute
	writeQueue      = 8
)

type peer struct {
	compact     bool   // Opt-in host header AND operator site-readiness flag.
	pendingRoom string // Broker-minted room awaiting register2; not client-selected.
	role        role
	source      string
	room        *room
	out         chan outbound
	done        chan struct{}
	ended       bool
	reason      string
	deadline    time.Time
	timer       *time.Timer
	rate        burstWindow
}
type room struct {
	id           string
	ticket       [sha256.Size]byte // Stored only as a digest, zeroed on claim or terminal cleanup.
	host, viewer *peer
	phase        phase
	deadline     time.Time
	timer        *time.Timer
}
type sourceUse struct {
	sockets, rooms int
	last           time.Time
	rate           *rate.Limiter
}

// All registry, room and peer transitions including ticket consumption and
// output ordering take this single lock. No socket IO or waits under the lock.
type Broker struct {
	mu          sync.Mutex
	cfg         Config
	rooms       map[string]*room
	peers       map[*peer]struct{}
	sources     map[string]*sourceUse
	upgradeRate *rate.Limiter
	sockets     int
	nextSweep   time.Time
	closed      bool
	handlers    sync.WaitGroup // Add under mu before reserve releases its lock; never Add after closed.
}

func perMinute(n int) *rate.Limiter { return rate.NewLimiter(rate.Limit(n)/60, n) }

func New(c Config) (*Broker, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	c.STUNURLs = append([]string(nil), c.STUNURLs...)
	c.TURNURLs = append([]string(nil), c.TURNURLs...)
	c.TURNSecret = append([]byte(nil), c.TURNSecret...)
	return &Broker{cfg: c, rooms: make(map[string]*room), peers: make(map[*peer]struct{}), sources: make(map[string]*sourceUse), upgradeRate: perMinute(c.MaxSockets * 4)}, nil
}

// Reserve before validating credentials/upgrading. The TCP peer, never a
// forwarded header or WS Origin, owns this budget. Idle rate buckets expire.
func (b *Broker) reserve(source string, now time.Time) (status int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return http.StatusServiceUnavailable
	}
	if !b.upgradeRate.AllowN(now, 1) {
		return http.StatusTooManyRequests
	}
	if !now.Before(b.nextSweep) {
		for ip, s := range b.sources {
			if s.sockets == 0 && s.rooms == 0 && now.Sub(s.last) >= sourceRetention {
				delete(b.sources, ip)
			}
		}
		b.nextSweep = now.Add(5 * time.Second)
	}
	s := b.sources[source]
	if s == nil {
		if len(b.sources) >= max(64, 4*b.cfg.MaxSockets) {
			return http.StatusTooManyRequests
		}
		s = &sourceUse{rate: perMinute(b.cfg.UpgradesPerMinute)}
		b.sources[source] = s
	}
	s.last = now
	if !s.rate.AllowN(now, 1) || b.sockets >= b.cfg.MaxSockets || s.sockets >= b.cfg.SocketsPerSource {
		return http.StatusTooManyRequests
	}
	b.sockets++
	s.sockets++
	b.handlers.Add(1)
	return 0
}
func (b *Broker) release(source string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sockets--
	b.sources[source].sockets--
	b.sources[source].last = time.Now()
	b.handlers.Done()
}

func (b *Broker) connect(which role, source string, compact bool) *peer {
	b.mu.Lock()
	defer b.mu.Unlock()
	p := &peer{role: which, source: source, compact: compact, out: make(chan outbound, writeQueue), done: make(chan struct{}), deadline: time.Now().Add(firstFrameTTL)}
	b.peers[p] = struct{}{}
	if b.closed {
		b.terminateLocked(p, "closed")
		return p
	}
	p.timer = time.AfterFunc(time.Until(p.deadline), func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if p.room == nil && !p.ended {
			b.terminateLocked(p, "expired")
		}
	})
	return p
}

// A single, absolute deadline for each phase, including one shared deadline
// for BOTH negotiation messages. Ping/traffic never renews any deadline.
func (b *Broker) deadlineLocked(r *room, until time.Time) {
	if r.timer != nil {
		r.timer.Stop()
	}
	r.deadline = until
	r.timer = time.AfterFunc(time.Until(until), func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.rooms[r.id] == r && r.deadline == until && !time.Now().Before(until) {
			b.terminateLocked(r.host, "expired")
		}
	})
}

func (b *Broker) endPeerLocked(p *peer, reason string) {
	if p == nil || p.ended {
		return
	}
	if p.timer != nil {
		p.timer.Stop()
		p.timer = nil
	}
	p.room = nil
	p.pendingRoom = ""
	p.ended = true
	p.reason = reason
	delete(b.peers, p)
	close(p.done) // publishes reason to writer; its terminal message cannot be dropped by a full queue.
}
func (b *Broker) terminateLocked(p *peer, reason string) {
	if p.ended {
		return
	}
	r := p.room
	if r == nil {
		b.endPeerLocked(p, reason)
		return
	}
	delete(b.rooms, r.id)
	b.sources[r.host.source].rooms--
	r.ticket = [sha256.Size]byte{}
	if r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
	b.endPeerLocked(r.host, reason)
	b.endPeerLocked(r.viewer, reason)
	r.host = nil
	r.viewer = nil
	r.id = ""
}
func (b *Broker) terminate(p *peer, reason string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.terminateLocked(p, reason)
}

// Close also ends hijacked connections, which net/http shutdown cannot close.
func (b *Broker) Close() {
	b.mu.Lock()
	b.closed = true
	for p := range b.peers {
		b.terminateLocked(p, "closed")
	}
	b.mu.Unlock()
	b.handlers.Wait()
}

func (b *Broker) sendLocked(p *peer, m outbound) bool {
	select {
	case p.out <- m:
		return true
	default:
		b.terminateLocked(p, "busy")
		return false
	}
}

func (b *Broker) firstLocked(p *peer, m inbound, now time.Time) {
	if !now.Before(p.deadline) {
		b.terminateLocked(p, "expired")
		return
	}
	switch {
	case p.role == host:
		// Hosts never supply a room ID, even after a previous session is closed.
		if !(m.kind == "create" && p.pendingRoom == "" || m.kind == "register2" && p.pendingRoom != "" && m.room == "") {
			b.terminateLocked(p, "invalid")
			return
		}
		s := b.sources[p.source]
		if len(b.rooms) >= b.cfg.MaxRooms || s.rooms >= b.cfg.RoomsPerSource {
			b.terminateLocked(p, "busy")
			return
		}
		id, t := p.pendingRoom, m.ticket
		if m.kind == "create" {
			var err error
			if id, err = newToken(16); err != nil {
				b.terminateLocked(p, "busy")
				return
			}
			if p.compact {
				p.pendingRoom = id
				b.sendLocked(p, outbound{Type: "prepare2", Room: id})
				return // No live room yet; keep the original absolute first-frame timer.
			}
			if t, err = newToken(32); err != nil {
				b.terminateLocked(p, "busy")
				return
			}
		}
		p.pendingRoom = ""
		if b.rooms[id] != nil { // Never replace or attach to an existing room.
			b.terminateLocked(p, "busy")
			return
		}
		r := &room{id: id, host: p, phase: invited, ticket: sha256.Sum256([]byte(t))}
		p.room = r
		b.rooms[id] = r
		s.rooms++
		b.deadlineLocked(r, now.Add(b.cfg.InviteTTL))
		b.sendLocked(p, outbound{Type: "created", Room: id, Ticket: t, TTL: int((b.cfg.InviteTTL + time.Second - 1) / time.Second)})
	case p.role == viewer && m.kind == "join":
		r := b.rooms[m.room]
		d := sha256.Sum256([]byte(m.ticket))
		if r == nil || r.phase != invited || subtle.ConstantTimeCompare(d[:], r.ticket[:]) != 1 {
			b.terminateLocked(p, "invalid")
			return
		}
		if !now.Before(r.deadline) {
			b.terminateLocked(r.host, "expired")
			b.terminateLocked(p, "invalid")
			return
		}
		r.ticket = [sha256.Size]byte{}
		r.viewer = p
		p.room = r
		r.phase = awaitingApproval
		b.deadlineLocked(r, now.Add(b.cfg.ApprovalTTL))
		if b.sendLocked(p, outbound{Type: "waiting"}) {
			b.sendLocked(r.host, outbound{Type: "joined", Proof: m.proof})
		}
	default:
		b.terminateLocked(p, "invalid")
		return
	}
	if p.timer != nil {
		p.timer.Stop()
		p.timer = nil
	}
}

func (b *Broker) handle(p *peer, m inbound) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if p.ended {
		return
	}
	now := time.Now()
	if !p.rate.allow(now) {
		b.terminateLocked(p, "busy")
		return
	}
	r := p.room
	if r == nil {
		b.firstLocked(p, m, now)
		return
	}
	if !now.Before(r.deadline) {
		b.terminateLocked(p, "expired")
		return
	}
	switch {
	case m.kind == "end":
		if m.reason == "denied" && p.role != host {
			b.terminateLocked(p, "invalid")
			return
		}
		b.terminateLocked(p, m.reason)
	case m.kind == "ping":
		b.sendLocked(p, outbound{Type: "pong"})
	case r.phase == awaitingApproval && p.role == host && m.kind == "approve":
		hi, e := b.cfg.ice(now)
		if e != nil {
			b.terminateLocked(p, "busy")
			return
		}
		vi, e := b.cfg.ice(now)
		if e != nil {
			b.terminateLocked(p, "busy")
			return
		}
		r.phase = awaitingOffer
		b.deadlineLocked(r, now.Add(b.cfg.NegotiationTTL))
		if b.sendLocked(r.host, outbound{Type: "approved", ICE: &hi}) {
			b.sendLocked(r.viewer, outbound{Type: "approved", ICE: &vi})
		}
	case r.phase == awaitingOffer && p.role == viewer && m.kind == "offer":
		r.phase = awaitingAnswer
		b.sendLocked(r.host, outbound{Type: m.kind, SDP: m.sdp, MAC: m.mac})
	case r.phase == awaitingAnswer && p.role == host && m.kind == "answer":
		r.phase = active
		b.deadlineLocked(r, now.Add(b.cfg.ActiveTTL))
		b.sendLocked(r.viewer, outbound{Type: m.kind, SDP: m.sdp, MAC: m.mac})
	default:
		b.terminateLocked(p, "invalid")
	}
}
