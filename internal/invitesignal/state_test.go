package invitesignal

import (
	"crypto/sha256"
	"net/http"
	"strconv"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// Direct registry fixtures under Go's virtual clock exercise only synthetic data;
// transport, credential, real TLS and close behavior have separate loopback tests.
type stateFixture struct {
	b     *Broker
	owned []*peer
}

func stateSetup(t *testing.T, c Config) *stateFixture {
	t.Helper()
	b, e := New(c)
	if e != nil {
		t.Fatalf("test broker: %v", e)
	}
	return &stateFixture{b: b}
}
func (x *stateFixture) socket(t *testing.T, which role, ip string) *peer {
	t.Helper()
	if code := x.b.reserve(ip, time.Now()); code != 0 {
		t.Fatalf("fixture could not reserve slot: %d", code)
	}
	p := x.b.connect(which, ip, false)
	x.owned = append(x.owned, p)
	return p
}
func (x *stateFixture) close() {
	for _, p := range x.owned {
		x.b.terminate(p, "closed")
		x.b.release(p.source)
	}
	x.b.Close()
}
func pull(t *testing.T, p *peer, kind string) outbound {
	t.Helper()
	select {
	case m := <-p.out:
		if m.Type != kind {
			t.Fatalf("wanted %s, unexpected message kind %s", kind, m.Type)
		}
		return m
	default:
		t.Fatalf("missing %s", kind)
		return outbound{}
	}
}
func (x *stateFixture) create(t *testing.T, ip string) (*peer, outbound) {
	t.Helper()
	p := x.socket(t, host, ip)
	x.b.handle(p, inbound{kind: "create"})
	return p, pull(t, p, "created")
}
func joinMsg(m outbound) inbound {
	return inbound{kind: "join", room: m.Room, ticket: m.Ticket, proof: fixtureToken(32, 2)}
}
func (x *stateFixture) join(t *testing.T, h *peer, m outbound) *peer {
	t.Helper()
	v := x.socket(t, viewer, "127.0.0.2")
	x.b.handle(v, joinMsg(m))
	pull(t, v, "waiting")
	pull(t, h, "joined")
	return v
}
func (x *stateFixture) approve(t *testing.T, h, v *peer) {
	t.Helper()
	x.b.handle(h, inbound{kind: "approve"})
	for _, p := range []*peer{h, v} {
		res := pull(t, p, "approved")
		if res.ICE == nil || len(*res.ICE) != 0 {
			t.Fatal("empty operator ICE policy changed")
		}
	}
}
func offerForTest(kind string) inbound {
	return inbound{kind: kind, sdp: "v=0\r\ns=fixture\r\n", mac: fixtureToken(32, 1)}
}
func expectEnd(t *testing.T, p *peer, want string) {
	t.Helper()
	select {
	case <-p.done:
		if p.reason != want {
			t.Fatalf("expected %s got %s", want, p.reason)
		}
	default:
		t.Fatal("socket not ended")
	}
}

func TestAbsoluteDeadlinesReclaimEveryPhase(t *testing.T) {
	for _, stage := range []string{"first", "invite", "approval", "offer", "answer", "active"} {
		t.Run(stage, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := testConfig()
				c.InviteTTL = time.Second
				c.ApprovalTTL = 2 * time.Second
				c.NegotiationTTL = 3 * time.Second
				c.ActiveTTL = 4 * time.Second
				x := stateSetup(t, c)
				defer x.close()
				if stage == "first" {
					p := x.socket(t, host, "127.0.0.1")
					time.Sleep(firstFrameTTL)
					synctest.Wait()
					expectEnd(t, p, "expired")
					return
				}
				h, m := x.create(t, "127.0.0.1")
				r := h.room
				var v *peer
				ttl := c.InviteTTL
				if stage != "invite" {
					v = x.join(t, h, m)
					ttl = c.ApprovalTTL
				}
				if stage == "offer" || stage == "answer" || stage == "active" {
					x.approve(t, h, v)
					ttl = c.NegotiationTTL
				}
				if stage == "answer" || stage == "active" {
					time.Sleep(2 * time.Second)
					x.b.handle(v, offerForTest("offer"))
					pull(t, h, "offer")
					ttl -= 2 * time.Second
				}
				if stage == "active" {
					x.b.handle(h, offerForTest("answer"))
					pull(t, v, "answer")
					ttl = c.ActiveTTL
				}
				time.Sleep(ttl / 2)
				x.b.handle(h, inbound{kind: "ping"})
				pull(t, h, "pong")
				time.Sleep(ttl - ttl/2)
				synctest.Wait()
				expectEnd(t, h, "expired")
				if v != nil {
					expectEnd(t, v, "expired")
				}
				if len(x.b.rooms) != 0 || x.b.sources[h.source].rooms != 0 || r.host != nil || r.viewer != nil || r.ticket != ([sha256.Size]byte{}) {
					t.Fatal("expiry retained room or ticket")
				}
			})
		})
	}
}

func TestAtomicClaimReplayAndWrongTicketIsolation(t *testing.T) {
	x := stateSetup(t, testConfig())
	defer x.close()
	h, m := x.create(t, "127.0.0.1")
	r := h.room
	v := x.socket(t, viewer, "127.0.0.2")
	bad := joinMsg(m)
	bad.ticket = fixtureToken(32, 7)
	x.b.handle(v, bad)
	expectEnd(t, v, "invalid")
	const n = 20
	var contenders [n]*peer
	for i := range contenders {
		contenders[i] = x.socket(t, viewer, "127.0.0.2")
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	for _, p := range contenders {
		wg.Go(func() { <-start; x.b.handle(p, joinMsg(m)) })
	}
	close(start)
	wg.Wait()
	wins := 0
	for _, p := range contenders {
		if p == r.viewer {
			wins++
			pull(t, p, "waiting")
		} else {
			expectEnd(t, p, "invalid")
		}
	}
	if wins != 1 || r.ticket != ([sha256.Size]byte{}) {
		t.Fatal("ticket not consumed once")
	}
	if pull(t, h, "joined").Proof != joinMsg(m).proof || len(h.out) != 0 {
		t.Fatal("duplicate or modified claim")
	}
	x.b.handle(h, inbound{kind: "end", reason: "denied"})
	expectEnd(t, h, "denied")
	replay := x.socket(t, viewer, "127.0.0.2")
	x.b.handle(replay, joinMsg(m))
	expectEnd(t, replay, "invalid")
	if len(x.b.rooms) != 0 {
		t.Fatal("replayed closed room")
	}
}

func TestIllegalRoleOrPhaseCannotRelay(t *testing.T) {
	for _, tc := range []struct {
		name, kind                  string
		who                         role
		approved, offered, answered bool
	}{
		{"early-offer", "offer", viewer, false, false, false}, {"native-offer", "offer", host, true, false, false}, {"view-approve", "approve", viewer, false, false, false}, {"early-answer", "answer", host, true, false, false}, {"viewer-answer", "answer", viewer, true, true, false}, {"twice-offer", "offer", viewer, true, true, false}, {"twice-approve", "approve", host, true, false, false}, {"twice-answer", "answer", host, true, true, true}, {"no-renegotiation", "offer", viewer, true, true, true}, {"no-relay", "relay", host, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := stateSetup(t, testConfig())
			defer x.close()
			h, m := x.create(t, "127.0.0.1")
			v := x.join(t, h, m)
			if tc.approved {
				x.approve(t, h, v)
			}
			if tc.offered {
				x.b.handle(v, offerForTest("offer"))
				pull(t, h, "offer")
			}
			if tc.answered {
				x.b.handle(h, offerForTest("answer"))
				pull(t, v, "answer")
			}
			p := h
			if tc.who == viewer {
				p = v
			}
			x.b.handle(p, offerForTest(tc.kind))
			expectEnd(t, h, "invalid")
			expectEnd(t, v, "invalid")
			if len(v.out)+len(h.out) != 0 || len(x.b.rooms) != 0 {
				t.Fatal("unexpected forwarding or retained seat")
			}
		})
	}
}

func TestSocketSourceAndRateQuotas(t *testing.T) {
	c := testConfig()
	c.MaxSockets = 3
	c.SocketsPerSource = 2
	c.UpgradesPerMinute = 3
	b, e := New(c)
	if e != nil {
		t.Fatal(e)
	}
	now := time.Now()
	a, z := "127.0.0.1", "127.0.0.2"
	if b.reserve(a, now) != 0 || b.reserve(a, now) != 0 || b.reserve(a, now) != http.StatusTooManyRequests || b.reserve(z, now) != 0 || b.reserve(z, now) != http.StatusTooManyRequests {
		t.Fatal("source/global socket budgets not enforced")
	}
	b.release(a)
	b.release(a)
	b.release(z)
	if b.reserve(a, now) != http.StatusTooManyRequests {
		t.Fatal("rate quota not held after release")
	}
	if b.reserve(a, now.Add(2*time.Minute)) != 0 || len(b.sources) != 1 || b.sources[z] != nil {
		t.Fatal("idle source cleanup/recovery failed")
	}
	b.release(a)
	b.Close()
	if b.reserve(a, now.Add(3*time.Minute)) != http.StatusServiceUnavailable || b.sockets != 0 {
		t.Fatal("closed broker accepted a socket")
	}
}
func TestSourceBucketRegistryIsBounded(t *testing.T) {
	c := testConfig()
	c.MaxSockets = 1
	b, e := New(c)
	if e != nil {
		t.Fatal(e)
	}
	defer b.Close()
	now := time.Now()
	for i := 0; i < 64; i++ {
		src := "127.0.0." + strconv.Itoa(i+1)
		if b.reserve(src, now.Add(time.Duration(i)*20*time.Second)) != 0 {
			t.Fatal("fixture admission failed")
		}
		b.release(src)
		b.sources[src].last = now.Add(time.Hour)
	}
	if b.reserve("127.0.0.222", now.Add(30*time.Minute)) != http.StatusTooManyRequests || len(b.sources) != 64 {
		t.Fatal("source registry unbounded")
	}
}
func TestRoomQuotaAndMessageBudgetRecovery(t *testing.T) {
	c := testConfig()
	c.MaxRooms = 2
	c.RoomsPerSource = 1
	x := stateSetup(t, c)
	defer x.close()
	h, _ := x.create(t, "127.0.0.1")
	extra := x.socket(t, host, "127.0.0.1")
	x.b.handle(extra, inbound{kind: "create"})
	expectEnd(t, extra, "busy")
	h2, _ := x.create(t, "127.0.0.2")
	h3 := x.socket(t, host, "127.0.0.3")
	x.b.handle(h3, inbound{kind: "create"})
	expectEnd(t, h3, "busy")
	for range 7 {
		x.b.handle(h, inbound{kind: "ping"})
		pull(t, h, "pong")
	}
	x.b.handle(h, inbound{kind: "ping"})
	expectEnd(t, h, "busy")
	if x.b.sources[h.source].rooms != 0 || x.b.sources[h2.source].rooms != 1 {
		t.Fatal("busy should release exactly one source room")
	}
	h4, _ := x.create(t, h.source)
	x.b.handle(h4, inbound{kind: "end", reason: "closed"})
	expectEnd(t, h4, "closed")
}
func TestSlowWriterDoesNotBlockUnrelatedRooms(t *testing.T) {
	x := stateSetup(t, testConfig())
	defer x.close()
	h, _ := x.create(t, "127.0.0.1")
	other, _ := x.create(t, "127.0.0.2")
	x.b.mu.Lock()
	for range writeQueue {
		x.b.sendLocked(h, outbound{Type: "pong"})
	}
	ok := x.b.sendLocked(h, outbound{Type: "pong"})
	x.b.mu.Unlock()
	if ok {
		t.Fatal("queue limit")
	}
	expectEnd(t, h, "busy")
	x.b.handle(other, inbound{kind: "ping"})
	pull(t, other, "pong")
}
