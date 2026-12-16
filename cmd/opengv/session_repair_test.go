package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"opengv/internal/ident"
	"opengv/internal/proto"
)

// The real receive/assembler, decoder ordering, gap timer, capability and
// writer share one simulated clock. Nothing is registered on the network.
func TestSessionLANRepairDeadline(t *testing.T) {
	for _, tc := range []string{"fixed", "unanswered", "ordinary reorder", "stale pong", "large RTT", "no evidence", "legacy", "not limited", "unbound", "denied", "busy writer", "sampling", "withdrawn"} {
		t.Run(tc, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				d := decoderSample(4, 4, "d3d11")
				r := startDecodeRig(false, false, true, d.open, func(l *liveLink) {
					l.gapTimer = time.NewTimer(time.Hour)
					l.gapTimer.Stop()
					l.repair = newLANRepair()
					l.presenter.pipeline = &loopbackPipeline{}
					l.presenter.model.quality.authorized = tc != "denied"
					l.lastPong, l.rtt = time.Now(), time.Millisecond
					switch tc {
					case "large RTT":
						l.rtt = 3 * time.Millisecond
					case "stale pong":
						l.lastPong = time.Now().Add(-4 * time.Second)
					case "no evidence":
						l.lastPong = time.Time{}
					case "unbound":
						l.repair = nil
					}
				})
				defer r.cancel()
				l := r.link
				defer l.gapTimer.Stop()
				pi := ident.PeerInfo{VideoRepairV1: tc != "legacy", LimitedAssist: tc != "not limited"}
				l.applyPeerInfo(prefPeerInfo(t, pi))
				if tc == "busy writer" {
					l.writeMu.Lock()
				}
				if tc == "sampling" {
					l.pingMu.Lock()
				}
				run := func() {
					if l.repair != nil {
						go func() {
							if err := l.sendRepairs(ctx); err != nil {
								t.Error(err)
							}
						}()
					}
				}
				if tc != "ordinary reorder" && tc != "withdrawn" {
					run()
				}
				r.send(65534, true)
				r.receive(t, liveTestFragment(65535, 0, 2, []byte{0, 0}), liveTestFragment(0, 0, 1, []byte{0, 0, 1, 0x41}))
				tail := liveTestFragment(65535, 1, 2, []byte{1, 0x41})
				switch tc {
				case "sampling":
					l.pingMu.Unlock()
				case "busy writer":
					l.writeMu.Unlock()
				case "ordinary reorder":
					r.receive(t, tail)
					run()
				case "withdrawn":
					pi.VideoRepairV1 = false
					l.applyPeerInfo(prefPeerInfo(t, pi))
					pi.VideoRepairV1 = true
					l.applyPeerInfo(prefPeerInfo(t, pi))
					run()
				}
				synctest.Wait()
				var want bytes.Buffer
				asked := tc == "fixed" || tc == "unanswered"
				if asked {
					req := proto.VideoRepair{FrameID: 65535, FragCount: 2, First: 1, Last: 1}
					_ = proto.WriteMsg(&want, proto.CtrlVideoRepair, req.Marshal())
				}
				if !bytes.Equal(r.wire.snapshot(), want.Bytes()) {
					t.Fatalf("offer got %x, want %x", r.wire.snapshot(), want.Bytes())
				}
				result := map[string]string{
					"fixed": "sent", "unanswered": "sent", "ordinary reorder": "inactive", "withdrawn": "inactive",
					"large RTT": "budget", "stale pong": "no-rtt", "no evidence": "no-rtt",
					"sampling": "rtt-busy", "busy writer": "writer-busy",
				}
				sample := l.presenter.pipeline.sample(0)
				if sample.Repair != result[tc] || asked && sample.RepairRTTUS != 1000 || sample.RepairAgeUS != 0 {
					t.Fatalf("repair=%q RTT=%dµs age=%dµs", sample.Repair, sample.RepairRTTUS, sample.RepairAgeUS)
				}
				time.Sleep(lanReorderGrace - time.Millisecond)
				synctest.Wait()
				if tc == "fixed" {
					r.receive(t, tail, tail)
				}
				if !bytes.Equal(r.wire.snapshot(), want.Bytes()) {
					t.Fatal("early IDR or duplicate repair")
				}
				time.Sleep(2 * time.Millisecond)
				synctest.Wait()
				feeds := 3
				if tc != "fixed" && tc != "ordinary reorder" {
					_ = proto.WriteMsg(&want, proto.CtrlKeyframe, nil)
					feeds = 1
				}
				if !bytes.Equal(r.wire.snapshot(), want.Bytes()) || d.feeds != feeds {
					t.Fatalf("control %x / %x, decoded %d / %d", r.wire.snapshot(), want.Bytes(), d.feeds, feeds)
				}
			})
		})
	}
}

func TestSessionLANRepairScopeAndBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		wire := &decodeWire{}
		l := &liveLink{ctrl: wire, repair: newLANRepair(), lastPong: time.Now()}
		l.repair.enabled.Store(true)
		offer := func(id uint16) repairOffer {
			return repairOffer{request: proto.VideoRepair{FrameID: id, FragCount: 2}, deadline: time.Now().Add(lanReorderGrace)}
		}
		probe := offer(0)
		l.watchOnly = true
		if _, reason := l.repairWindow(&probe, time.Now()); reason == "" {
			t.Fatal("watch")
		}
		l.watchOnly, l.videoOnly = false, true
		if _, reason := l.repairWindow(&probe, time.Now()); reason == "" {
			t.Fatal("video only")
		}
		l.videoOnly = false
		go func() {
			if err := l.sendRepairs(ctx); err != nil {
				t.Error(err)
			}
		}()
		feed := func(id uint16) {
			l.repair.offers <- offer(id)
			synctest.Wait()
		}
		for i := range 32 {
			feed(uint16(i))
			time.Sleep(5 * time.Millisecond)
		}
		if n := len(wire.snapshot()); n != 8*(4+proto.VideoRepairSize) {
			t.Fatalf("budget exceeded or underused: %d", n)
		}
		time.Sleep(time.Second)
		feed(32)
		if len(wire.snapshot()) != 9*(4+proto.VideoRepairSize) {
			t.Fatal("budget never reopened")
		}
	})
}

type repairFailConn struct {
	net.Conn
	deadline time.Time
	written  int
	closed   bool
}

func TestSessionRepairSameTick(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &liveLink{gapTimer: time.NewTimer(time.Hour), repair: newLANRepair()}
		defer l.gapTimer.Stop()
		l.repair.enabled.Store(true)
		r := decodeRig{link: l, units: make(chan sessionAccessUnit, 3)}
		for _, id := range []uint16{65535, 1} {
			r.receive(t, liveTestFragment(id, 0, 2, []byte{0, 0}), liveTestFragment(id+1, 0, 1, []byte{0, 0, 1, 0x41}))
			select {
			case offer := <-l.repair.offers:
				if offer.request.FrameID != id || offer.deadline != time.Now().Add(lanReorderGrace) || offer.holdStart != time.Now() {
					t.Fatalf("wrong reference: %+v", offer)
				}
			default:
				t.Fatal("consecutive holds collapsed at", id)
			}
		}
		if l.repair.epoch.Load() != 2 {
			t.Fatal("first offer not invalidated")
		}
	})
}

func TestSessionLANRepairSameTickBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		const rtt = 750 * time.Microsecond
		const limit = lanReorderGrace - rtt - time.Millisecond
		wire := &repairFailConn{written: 4 + proto.VideoRepairSize}
		p := &loopbackPipeline{}
		l := liveLink{
			ctrl: wire, repair: newLANRepair(), presenter: &livePresenter{pipeline: p},
			pendingPing: now, pingStart: now.Add(-rtt),
		}
		l.pong(now)
		l.repair.enabled.Store(true)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go func() {
			if err := l.sendRepairs(ctx); err != nil {
				t.Error(err)
			}
		}()
		// Same Go tick. A single nanosecond past the margin must not
		// write or spend the rate limit; exactly on it still fits.
		for _, age := range []time.Duration{lanReorderGrace, limit + 1, limit} {
			l.repair.offers <- repairOffer{
				request:  proto.VideoRepair{FragCount: 2},
				deadline: now.Add(lanReorderGrace), holdStart: now.Add(-age),
			}
			synctest.Wait()
			got := p.sample(0)
			if got.RepairAgeUS != age.Microseconds() || got.RepairRTTUS != rtt.Microseconds() {
				t.Fatalf("age %v: trace %dµs / %dµs", age, got.RepairAgeUS, got.RepairRTTUS)
			}
			if age > limit {
				if got.Repair != "budget" || !wire.deadline.IsZero() {
					t.Fatal("late request reached writer", got.Repair, wire.deadline)
				}
			} else if got.Repair != "sent" || wire.deadline != now.Add(lanReorderGrace-age) {
				t.Fatal("wrong remaining write budget", got.Repair, wire.deadline)
			}
		}
		// Conversely, a younger frame-clock age cannot revive an earlier Go deadline.
		deadline := now.Add(rtt + time.Millisecond - 1)
		o := repairOffer{deadline: deadline, holdStart: now}
		if _, reason := l.repairWindow(&o, now); reason != "budget" || o.deadline != deadline {
			t.Fatal("extended absolute deadline", reason, o.deadline)
		}
		// A missing start stamp must not be paired with a later
		// high-resolution reading. Only the original Go deadline counts.
		o = repairOffer{deadline: now.Add(lanReorderGrace)}
		if _, reason := l.repairWindow(&o, now.Add(200*time.Microsecond)); reason != "" || o.deadline != now.Add(lanReorderGrace) {
			t.Fatal("incomplete counter pair shortened the budget", reason, o.deadline)
		}
		if _, reason := l.repairWindow(&o, now.Add(limit+1)); reason != "budget" {
			t.Fatal("missing counter bypassed the Go deadline", reason)
		}
	})
}

func (w *repairFailConn) SetWriteDeadline(d time.Time) error { w.deadline = d; return nil }
func (w *repairFailConn) Write([]byte) (int, error)          { return w.written, nil }
func (w *repairFailConn) Close() error                       { w.closed = true; return nil }

func TestSessionLANRepairWriterDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// A stalled writer cannot extend the normal recovery interval
		// or corrupt the next message with a partial request.
		a, b := net.Pipe()
		defer a.Close()
		defer b.Close()
		l := liveLink{ctrl: a}
		start := time.Now()
		offer := repairOffer{request: proto.VideoRepair{FragCount: 2}, deadline: start.Add(lanReorderGrace)}
		if result, err := l.writeRepair(offer); err != nil || result != "write-timeout" || time.Since(start) != lanReorderGrace {
			t.Fatal("write budget", err, time.Since(start))
		}
		got := make(chan uint32, 1)
		go func() { k, _ := proto.ReadType(b); got <- k }()
		if err := l.send(proto.CtrlKeyframe, nil); err != nil || <-got != proto.CtrlKeyframe {
			t.Fatal("next request", err)
		}
		short := &repairFailConn{written: 5}
		l.ctrl = short
		if result, err := l.writeRepair(offer); !errors.Is(err, io.ErrShortWrite) || result != "write-failed" || !short.closed {
			t.Fatal("partial frame did not end broken control link")
		}
	})
}
