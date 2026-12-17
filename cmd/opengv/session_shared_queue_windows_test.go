package main

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"opengv/internal/desktopcore"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

func sharedTestLink() *liveLink {
	l := &liveLink{started: time.Now(), decoderReady: make(chan struct{}), gapTimer: time.NewTimer(time.Hour), presenter: &livePresenter{allowGPU: true}}
	l.presenter.model.quality.authorized = true
	return l
}

// The first packet past warm-up used to skip the steady-state lease.
// A single small P could evict a reference where a two-packet P would not.
func TestSessionReadbackSharedWarmHandoff(t *testing.T) {
	for _, test := range []struct {
		name    string
		shared  bool
		split   bool
		expired bool
	}{
		{"shared one", true, false, false}, {"shared split", true, true, false},
		{"readback one", false, false, false}, {"readback split", false, true, false},
		{"shared expired", true, false, true}, {"readback expired", false, false, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				l := sharedTestLink()
				defer l.gapTimer.Stop()
				l.presenter.allowGPU = test.shared
				q := make(chan sessionAccessUnit, l.queueCapacity(144))
				pics := readbackBurst(12, "IPPP")
				seq := [][]byte{}
				for i, p := range pics {
					if test.split && i == 3 {
						seq = append(seq, liveTestFragment(p.id, 0, 2, p.data[:1]), liveTestFragment(p.id, 1, 2, p.data[1:]))
					} else {
						seq = append(seq, liveTestFragment(p.id, 0, 1, p.data))
					}
				}
				index := 0
				err := l.readVideo(t.Context(), func(context.Context) ([]byte, error) {
					if index == len(seq) {
						return nil, io.EOF
					}
					if index == 3 {
						time.Sleep(liveWarmupWindow)
						lease := liveWarmupWindow
						if !test.expired {
							lease += time.Millisecond
						}
						if test.shared {
							l.sharedUntil.Store(int64(lease))
						} else {
							l.readbackUntil.Store(int64(lease))
						}
					}
					p := seq[index]
					index++
					return p, nil
				}, q)
				if !errors.Is(err, io.EOF) {
					t.Fatal(err)
				}
				lost := l.receiver.TakePressureDrops()
				if test.expired {
					if lost == 0 || len(q) > liveQueueDepth {
						t.Fatal("expired lease retained extra pictures")
					}
				} else if lost != 0 || len(q) != len(pics) {
					t.Fatalf("warmup handoff: queued=%d lost=%d", len(q), lost)
				}
			})
		})
	}
}

// A transiently smaller startup limit must not override an already
// earned lease. Conversely neither crossing reopens a stalled decoder.
func TestSessionReadbackShrinkingHandoff(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		shared, proven, expired bool
	}{
		{"shared drain", true, true, false}, {"shared expired", true, true, true},
		{"AV1 readback", false, true, false}, {"no replacement", false, false, false}, {"readback expired", false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				l, s := sharedTestLink(), readbackServer()
				defer l.gapTimer.Stop()
				l.presenter.allowGPU = tc.shared
				l.codecMask = proto.AV1
				s.FPS = 165
				q := make(chan sessionAccessUnit, l.prepareVideoQueue(s, true))
				l.uhdFirstKey.Store(true)
				pics := readbackBurst(10, "IPPPPP")
				i := 0
				err := l.readVideo(t.Context(), func(context.Context) ([]byte, error) {
					if i == len(pics) {
						return nil, io.EOF
					}
					switch i {
					case 4:
						time.Sleep(115 * time.Millisecond)
						l.uhdBootLast.Store(int64(104 * time.Millisecond))
						until := 144 * time.Millisecond
						if tc.expired {
							until = 115 * time.Millisecond
						}
						if tc.shared {
							l.sharedUntil.Store(int64(108 * time.Millisecond))
							l.sharedProgress.Store(int64(until - sharedQueueLease))
						} else {
							l.readbackUntil.Store(int64(until))
							if tc.proven {
								at := l.started.Add(83 * time.Millisecond)
								l.lastReadbackMerge.Store(&at)
							}
						}
					case 5:
						time.Sleep(6 * time.Millisecond)
					}
					u := pics[i]
					i++
					return liveTestFragment(u.id, 0, 1, u.data), nil
				}, q)
				if !errors.Is(err, io.EOF) {
					t.Fatal(err)
				}
				lost := l.receiver.TakePressureDrops()
				if lost > 0 != (tc.expired || !tc.proven) || len(q)+int(lost) != len(pics) {
					t.Fatalf("queued=%d lost=%d", len(q), lost)
				}
			})
		})
	}
}

func TestSessionReadbackAV1BootExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, s := sharedTestLink(), readbackServer()
		defer l.gapTimer.Stop()
		l.presenter.allowGPU = false
		l.codecMask = proto.AV1
		capacity := l.prepareVideoQueue(s, true)
		l.uhdFirstKey.Store(true)
		merge := l.started.Add(80 * time.Millisecond)
		l.lastReadbackMerge.Store(&merge)
		until := l.started.Add(liveWarmupWindow)
		l.readbackUntil.Store(int64(166 * time.Millisecond))
		check := func(want int) {
			t.Helper()
			if got := l.warmQueueLimit(time.Now(), until, 5, capacity); got != want {
				t.Fatalf("t=%v limit=%d want %d", time.Since(l.started), got, want)
			}
		}
		time.Sleep(165 * time.Millisecond)
		check(7)
		time.Sleep(time.Millisecond)
		check(liveQueueDepth)
		l.readbackUntil.Store(int64(206 * time.Millisecond))
		time.Sleep(25 * time.Millisecond)
		check(7)
		time.Sleep(time.Millisecond)
		check(liveQueueDepth)
	})
}

func TestSessionReadbackSharedAdmission(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*liveLink, *proto.ServerInfo)
	}{
		{"no startup channel", func(l *liveLink, _ *proto.ServerInfo) { l.decoderReady = nil }},
		{"not LAN", func(l *liveLink, _ *proto.ServerInfo) { l.gapTimer = nil }},
		{"account", func(l *liveLink, _ *proto.ServerInfo) { l.desktop = struct{ nat.DesktopLink }{} }},
		{"watch", func(l *liveLink, _ *proto.ServerInfo) { l.watchOnly = true }},
		{"one-way", func(l *liveLink, _ *proto.ServerInfo) { l.videoOnly = true }},
		{"forced CPU", func(l *liveLink, _ *proto.ServerInfo) { l.presenter.allowGPU = false }},
		{"HD", func(_ *liveLink, s *proto.ServerInfo) { s.Width = 1920; s.Height = 1080 }},
		{"ordinary rate", func(_ *liveLink, s *proto.ServerInfo) { s.FPS = 119 }},
		{"outside supported rates", func(_ *liveLink, s *proto.ServerInfo) { s.FPS = 241 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l, s := sharedTestLink(), readbackServer()
			defer l.gapTimer.Stop()
			tc.change(l, &s)
			if l.newSharedQueuePlan(s, true).period != 0 {
				t.Fatal("unexpected extra queue")
			}
			if l.prepareVideoQueue(s, true) != l.queueCapacity(s.FPS) || l.uhdColdBase != 0 {
				t.Fatal("unexpected cold-start extension")
			}
		})
	}
}

func TestSessionReadbackSharedExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, s := sharedTestLink(), readbackServer()
		defer l.gapTimer.Stop()
		if l.newSharedQueuePlan(s, false).period != 0 || l.prepareVideoQueue(s, false) != l.queueCapacity(s.FPS) || l.uhdColdBase != 0 {
			t.Fatal("software decoder")
		}
		p := l.newSharedQueuePlan(s, true)
		output := func(shared bool, queued int) {
			at := time.Now()
			time.Sleep(time.Millisecond)
			p.completed(l, s, at, time.Millisecond, queued, shared)
		}
		healthy := func() {
			for range sharedQueueProof {
				output(true, 0)
			}
			if l.sharedQueueLimit(0) != sharedQueueDepth {
				t.Fatal("did not grant room")
			}
		}
		normal := func() {
			if l.sharedQueueLimit(0) != liveQueueDepth {
				t.Fatal("extra room without recent evidence")
			}
		}
		for range sharedQueueProof - 1 {
			output(true, 0)
		}
		normal()
		output(false, 0)
		normal()
		for range sharedQueueProof {
			at := time.Now()
			time.Sleep(p.period / 2)
			p.completed(l, s, at, p.period/2, 0, true)
		}
		normal()
		healthy()
		before := l.sharedUntil.Load()
		for range 12 {
			output(true, 3)
		}
		if before != l.sharedUntil.Load() {
			t.Fatal("backlog renewed its own deadline")
		}
		time.Sleep(sharedQueueLease - 12*time.Millisecond - 1)
		if l.sharedQueueLimit(0) != sharedQueueDepth {
			t.Fatal("existing lease ended early")
		}
		time.Sleep(1)
		normal()
		output(true, 0)
		normal()
		healthy()
		l.presenter.model.quality.appliedFPS = 60
		output(true, 0)
		normal()
		l.presenter.model.quality.appliedFPS = 0
		healthy()
		l.presenter.minimized = true
		output(true, 0)
		normal()
		l.presenter.minimized = false
		healthy()
		l.presenter.fallbackGPU.Store(true)
		normal()
		output(false, 0)
		l.presenter.fallbackGPU.Store(false)
		normal()
		healthy()
		p.clear(l)
		normal()
		l.presenter.mu.Lock()
		for range sharedQueueProof {
			output(true, 0)
		}
		l.presenter.mu.Unlock()
		normal()
		l.presenter.model.quality.authorized = false
		for range sharedQueueProof {
			output(true, 0)
		}
		normal()
	})
}

// A healthy delivery may smooth out one small scheduling variation. Two
// marginal drains never establish or sustain proof just by being adjacent.
func TestSessionReadbackSharedMarginalProof(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, s := sharedTestLink(), readbackServer()
		defer l.gapTimer.Stop()
		p := l.newSharedQueuePlan(s, true)
		step := func(d time.Duration) {
			start := time.Now()
			time.Sleep(d)
			p.completed(l, s, start, d, 0, true)
		}
		for range sharedQueueProof {
			step(time.Millisecond)
		}
		old := l.sharedUntil.Load()
		step(4 * time.Millisecond)
		if old == 0 || l.sharedUntil.Load() != old {
			t.Fatal("marginal frame renewed the grant")
		}
		step(time.Millisecond)
		if l.sharedUntil.Load() <= old {
			t.Fatal("missed confirmed catch-up")
		}
		old = l.sharedUntil.Load()
		step(5 * time.Millisecond)
		step(p.period - 5*time.Millisecond)
		if l.sharedUntil.Load() != old || p.good != 0 {
			t.Fatal("pair without spare time preserved proof")
		}
		for range sharedQueueProof {
			step(4 * time.Millisecond)
			step(time.Millisecond)
		}
		if l.sharedUntil.Load() != old {
			t.Fatal("marginal pairs trained a new grant")
		}
	})
}

func TestSessionReadbackSharedOneShot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, s := sharedTestLink(), readbackServer()
		defer l.gapTimer.Stop()
		p := l.newSharedQueuePlan(s, true)
		for range sharedQueueProof {
			at := time.Now()
			time.Sleep(time.Millisecond)
			p.completed(l, s, at, time.Millisecond, 0, true)
		}
		base := l.sharedUntil.Load()
		time.Sleep(p.period / 2)
		l.presenter.displayRequests = make(chan int, 1)
		l.presenter.displayRequests <- 1
		p.begin(l, time.Now(), time.Now())
		<-l.presenter.displayRequests
		p.begin(l, time.Now(), p.last.Add(-1))
		p.begin(l, time.Now().Add(2*p.period+1), time.Now())
		p.begin(l, time.Now(), time.Now().Add(1))
		p.begin(l, p.last.Add(2*p.period+1), p.last.Add(2*p.period+1))
		p.begin(l, time.Now(), p.last)
		l.presenter.fallbackGPU.Store(true)
		p.begin(l, time.Now(), time.Now())
		l.presenter.fallbackGPU.Store(false)
		if base == 0 || l.sharedUntil.Load() != base {
			t.Fatal("backlog, display change, invalid time or fallback extended the grant")
		}
		arrival := time.Now()
		time.Sleep(p.period / 4) // waiting in the queue earns no credit
		p.begin(l, time.Now(), arrival)
		if l.sharedUntil.Load() != base+int64(p.period/2) {
			t.Fatal("credited more or less than the actual idle time")
		}
		time.Sleep(p.period)
		p.begin(l, time.Now(), time.Now())
		if l.sharedUntil.Load() != base+int64(p.period/2) {
			t.Fatal("credited the same gap twice")
		}
		at := time.Now()
		time.Sleep(time.Millisecond)
		p.completed(l, s, at, time.Millisecond, 0, true)
		base = l.sharedUntil.Load()
		time.Sleep(p.period + 1)
		p.begin(l, time.Now(), time.Now())
		if l.sharedUntil.Load() != base+int64(p.period) || l.sharedQueueLimit(0) != sharedQueueDepth {
			t.Fatal("credit must be capped at one frame interval")
		}
		time.Sleep(sharedQueueLease - 2)
		if l.sharedQueueLimit(0) != sharedQueueDepth {
			t.Fatal("one-shot expired early")
		}
		time.Sleep(1)
		if l.sharedQueueLimit(0) != liveQueueDepth {
			t.Fatal("expired one-shot sustained an old backlog")
		}
	})
}

func TestSessionReadbackSharedOverrunBoundary(t *testing.T) {
	for _, scenario := range []string{"deadline", "switch", "fallback", "empty", "second stall"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				l, s := sharedTestLink(), readbackServer()
				defer l.gapTimer.Stop()
				p := l.newSharedQueuePlan(s, true)
				for range sharedQueueProof {
					at := time.Now()
					time.Sleep(time.Millisecond)
					p.completed(l, s, at, time.Millisecond, 0, true)
				}
				time.Sleep(p.period)
				at := time.Now()
				p.begin(l, at, at)
				check := func(queued, want int) {
					t.Helper()
					if got := l.sharedQueueLimit(queued); got != want {
						t.Fatalf("after %v with %d queued: limit=%d want=%d", time.Since(at), queued, got, want)
					}
				}
				time.Sleep(sharedQueueLease)
				check(5, liveQueueDepth) // expired without an existing burst
				l.receiver.QueueLimit = sharedQueueDepth
				check(liveQueueDepth-1, liveQueueDepth)
				check(liveQueueDepth, sharedQueueDepth)
				time.Sleep(sharedQueueOverrun - 1)
				check(6, sharedQueueDepth)
				queued := 6
				switch scenario {
				case "deadline":
					time.Sleep(1)
				case "switch":
					l.presenter.displayRequests = make(chan int, 1)
					l.presenter.displayRequests <- 1
				case "fallback":
					l.presenter.fallbackGPU.Store(true)
				case "empty":
					queued = 0
				}
				if scenario != "empty" && scenario != "second stall" {
					check(6, liveQueueDepth)
				}
				p.completed(l, s, at, time.Since(at), queued, true)
				if l.sharedFlight.Load() != 0 {
					t.Fatal("completed call still in flight")
				}
				l.presenter.fallbackGPU.Store(false)
				l.presenter.displayRequests = nil
				if scenario == "second stall" {
					p.begin(l, time.Now(), at.Add(p.period))
					check(queued, sharedQueueDrain)
					time.Sleep(sharedQueueLease - 1)
					check(queued, sharedQueueDrain)
					time.Sleep(1)
				}
				check(6, liveQueueDepth)
			})
		})
	}
}

func TestSessionReadbackSharedProvenRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, s := sharedTestLink(), readbackServer()
		defer l.gapTimer.Stop()
		p := l.newSharedQueuePlan(s, true)
		deliver := func(work time.Duration, queued int) {
			start := time.Now()
			time.Sleep(work)
			p.completed(l, s, start, work, queued, true)
		}
		recover := func() {
			for range sharedQueueProof / 2 {
				deliver(time.Millisecond, 0)
			}
		}
		recover()
		if l.sharedUntil.Load() != 0 {
			t.Fatal("fast recovery granted without full initial proof")
		}
		recover()
		deadline := l.sharedUntil.Load()
		time.Sleep(16 * time.Millisecond)
		deliver(time.Millisecond, 0) // a delivery gap, not decoder work
		if l.sharedUntil.Load() <= deadline {
			t.Error("brief scheduling gap discarded healthy delivery")
		}
		deadline = l.sharedUntil.Load()
		deliver(15*time.Millisecond, 2)
		deliver(13*time.Millisecond, 1)
		if l.sharedUntil.Load() != deadline {
			t.Fatal("a slow pair renewed the grant")
		}
		recover()
		if l.sharedUntil.Load() <= deadline {
			t.Error("missed demonstrated recovery inside the old lease")
		}
		deadline = l.sharedUntil.Load()
		deliver(10*time.Millisecond, 0)
		recover()
		if l.sharedUntil.Load() != deadline {
			t.Fatal("repeated stalls sustained their own lease")
		}
		recover()
		if l.sharedUntil.Load() <= deadline {
			t.Fatal("new uninterrupted proof could not renew")
		}
		deadline = l.sharedUntil.Load()
		deliver(sharedQueueLease, 0)
		recover()
		if l.sharedUntil.Load() != deadline || l.sharedQueueLimit(0) != liveQueueDepth {
			t.Fatal("reopened expired grant without eight clean deliveries")
		}
	})
}

func TestSessionReadbackSharedDrainLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, s := sharedTestLink(), readbackServer()
		defer l.gapTimer.Stop()
		p := l.newSharedQueuePlan(s, true)
		deliver := func(d time.Duration, n int) {
			start := time.Now()
			p.begin(l, start, start)
			time.Sleep(d)
			p.completed(l, s, start, d, n, true)
		}
		for range sharedQueueProof {
			deliver(time.Millisecond, 0)
		}
		deadline := l.sharedUntil.Load()
		l.receiver.QueueLimit = sharedQueueDepth
		deliver(38*time.Millisecond, 5)
		start := time.Now()
		p.begin(l, start, start.Add(-34*time.Millisecond))
		time.Sleep(12 * time.Millisecond)
		if l.sharedQueueLimit(3) != sharedQueueDrain || l.sharedQueueLimit(6) != 7 ||
			l.sharedQueueLimit(9) != sharedQueueDepth {
			t.Fatal("fresh output failed to protect a bounded drain")
		}
		l.receiver.QueueLimit = 7
		if l.sharedQueueLimit(7) != 7 {
			t.Fatal("growing a large backlog on the strength of progress alone")
		}
		time.Sleep(38 * time.Millisecond)
		if l.sharedQueueLimit(5) != liveQueueDepth {
			t.Fatal("stalled progress protected a backlog")
		}
		p.completed(l, s, start, sharedQueueLease, 4, true)
		for range 64 {
			deliver(time.Millisecond, 4)
		}
		if l.sharedUntil.Load() != deadline || l.sharedQueueLimit(4) != liveQueueDepth {
			t.Fatal("continuing overload extended its own deadline")
		}
	})
}

func TestSessionReadbackSharedBootWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, s := sharedTestLink(), readbackServer()
		defer l.gapTimer.Stop()
		capacity := l.prepareVideoQueue(s, true)
		start := time.Now()
		until := start.Add(liveWarmupWindow)
		limit := func(ms, queued, want int) {
			t.Helper()
			if n := l.warmQueueLimit(start.Add(time.Duration(ms)*time.Millisecond), until, queued, capacity); n != want {
				t.Fatalf("t=%d queue=%d limit=%d want %d", ms, queued, n, want)
			}
		}
		if capacity != 16 || l.uhdColdBase != 10 || l.receiver.QueueLimit != 10 {
			t.Fatal("unclaimed cold capacity")
		}
		limit(79, 9, 10)
		limit(80, 8, 3)
		l.uhdFirstKey.Store(true)
		limit(79, 9, 16)
		limit(80, 2, 3)
		limit(80, 8, 16)
		limit(111, 12, 16)
		limit(112, 12, 3)
		l.uhdBootLast.Store(int64(109 * time.Millisecond))
		l.receiver.QueueLimit = capacity
		limit(112, 12, 13)
		l.receiver.QueueLimit = 8
		limit(117, 8, 8)
		limit(119, 6, 7)
		limit(119, 2, 3)
		limit(129, 6, 3)
		l.uhdBootLast.Store(int64(155 * time.Millisecond))
		limit(149, 6, 3)
		limit(159, 6, 7)
		limit(160, 6, 3)
		l.presenter.fallbackGPU.Store(true)
		limit(79, 8, 10)
		limit(80, 8, 3)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		if err := l.waitDecoderReady(ctx); err != nil || time.Since(start) != 350*time.Millisecond {
			t.Fatal("unbounded or premature UHD registration")
		}
		close(l.decoderReady)
		if err := l.waitDecoderReady(ctx); err != nil || time.Since(start) != 350*time.Millisecond {
			t.Fatal("ready decoder waited")
		}
		cancel()
		if !errors.Is(l.waitDecoderReady(ctx), context.Canceled) {
			t.Fatal("ignored cancelled registration")
		}
	})
}

type pacedBootstrap struct {
	*readbackDecoder
	interval time.Duration
}

func (d *pacedBootstrap) Feed(b []byte) {
	if d.feeds > 0 {
		time.Sleep(d.interval)
	}
	d.readbackDecoder.Feed(b)
}

// The first offer can include the switch from AVC to the codec actually
// received on the wire. Use a tiny fake output, real assembly and ordering,
// and an accelerated clock. No second IDR is available to hide startup loss.
func TestSessionReadbackSharedFirstKey(t *testing.T) {
	for _, tc := range []struct {
		name           string
		fps            uint32
		codec          byte
		open, feed     time.Duration
		readback, fail bool
	}{
		{"AVC slow first output", 144, 0, 0, 81 * time.Millisecond, false, false},
		{"HEVC switch", 144, proto.HEVC, 44 * time.Millisecond, 45 * time.Millisecond, false, false},
		{"AV1 switch", 165, proto.AV1, 42 * time.Millisecond, 48 * time.Millisecond, false, false},
		{"HEVC readback", 144, proto.HEVC, 40 * time.Millisecond, 41 * time.Millisecond, true, false},
		{"AV1 readback", 144, proto.AV1, 35 * time.Millisecond, 48 * time.Millisecond, true, false},
		{"late catchup", 144, proto.HEVC, 23 * time.Millisecond, 85 * time.Millisecond, false, false},
		{"readback catchup", 144, proto.AV1, 25 * time.Millisecond, 50 * time.Millisecond, true, false},
		{"persistent pressure", 144, proto.HEVC, 25 * time.Millisecond, 50 * time.Millisecond, true, true},
		{"AV1 readback stalled", 144, proto.AV1, 45 * time.Millisecond, 120 * time.Millisecond, true, true},
		{"unused codec offer", 144, 0, 0, 90 * time.Millisecond, true, true},
		{"stalled", 144, 0, 0, 150 * time.Millisecond, false, true},
		{"hard frame count", 240, 0, 0, 80 * time.Millisecond, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := readbackServer()
				s.FPS = tc.fps
				tmp := sharedTestLink()
				defer tmp.gapTimer.Stop()
				tmp.codecMask = proto.AV1 | proto.HEVC
				tmp.presenter.allowGPU = !tc.readback
				q := make(chan sessionAccessUnit, tmp.prepareVideoQueue(s, true))
				d := newReadbackDecoder()
				d.firstFeedDelay = tc.feed
				r := startDecodeRigForServer(s, q, false, false, true, d.open, d.setup, func(l *liveLink) {
					l.started = time.Now()
					l.presenter.allowGPU = !tc.readback
					l.presenter.model.quality.authorized = true
					l.gapTimer = tmp.gapTimer
					l.codecMask = tmp.codecMask
					l.prepareVideoQueue(s, true)
					l.openModern = func(w, h, fps int, prefer bool, code byte) (liveVideoDecoder, error) {
						time.Sleep(tc.open)
						switch tc.name {
						case "late catchup":
							return &pacedBootstrap{d, 1300 * time.Microsecond}, nil
						case "readback catchup":
							return &pacedBootstrap{d, 4 * time.Millisecond}, nil
						case "persistent pressure":
							return &pacedBootstrap{d, 8 * time.Millisecond}, nil
						}
						return d, nil
					}
				})
				defer r.cancel()
				pics := readbackBurst(65530, "I"+strings.Repeat("P", 60)+"Z")
				i, peak := 0, 0
				err := r.link.readVideo(context.Background(), func(context.Context) ([]byte, error) {
					peak = max(peak, len(q))
					if i == len(pics) {
						return nil, io.EOF
					}
					time.Sleep(time.Second / time.Duration(s.FPS))
					pic := pics[i]
					data := proto.PackVideo(tc.codec, i == 0, pic.data)
					i++
					return liveTestFragment(pic.id, 0, 1, data), nil
				}, q)
				if !errors.Is(err, io.EOF) {
					t.Fatal(err)
				}
				time.Sleep(200 * time.Millisecond) // finish a paced final Feed
				synctest.Wait()
				drops := r.link.receiver.TakePressureDrops()
				t.Logf("capacity=%d peak=%d fed=%d/%d drops=%d", cap(q), peak, d.feeds, len(pics), drops)
				if r.link.receiver.QueueLimit != liveQueueDepth || cap(q) > 16 {
					t.Fatal("unbounded cold start")
				}
				if tc.fail {
					if drops == 0 || len(r.wire.snapshot()) == 0 {
						t.Fatal("a stalled decoder retained the initial backlog")
					}
					return
				}
				if drops != 0 || d.feeds != len(pics) || !strings.HasSuffix(d.shown, "Z") {
					t.Fatal("lost the initial reference")
				}
				r.wire.keyframesOnly(t, 0)
			})
		})
	}
}

// Replay driver delays observed in a real shared UHD session. Feed
// duration and texture evidence are scripted; use the real single producer,
// assembly, queue limit and reference order across 16-bit wrap. No IDR is
// provided after the start: a single lost reference loses the final picture.
func TestSessionReadbackSharedReferenceSpikes(t *testing.T) {
	for _, tc := range []struct {
		name            string
		fps             uint32
		slow            time.Duration
		noTexture, fail bool
	}{
		{"measured", 144, 41 * time.Millisecond, false, false},
		{"measured with jitter", 144, 41 * time.Millisecond, false, false},
		{"Feed after a full frame interval", 144, 49 * time.Millisecond, false, false},
		{"165", 165, 41 * time.Millisecond, false, false},
		{"240", 240, 32 * time.Millisecond, false, false},
		{"staggered", 144, 0, false, false},
		{"cluster", 144, 0, false, false},
		{"late second pause", 144, 0, false, false},
		{"late third pause", 144, 0, false, false},
		{"jitter before pause", 144, 0, false, false},
		{"two draining calls", 144, 0, false, false},
		{"late delivery before next packet", 144, 0, false, false},
		{"sustained overload", 144, 0, false, true},
		{"not shared", 144, 41 * time.Millisecond, true, true},
		{"decoder stopped", 144, 95 * time.Millisecond, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				l, s := sharedTestLink(), readbackServer()
				defer l.gapTimer.Stop()
				s.FPS = tc.fps
				p := l.newSharedQueuePlan(s, true)
				// Inter-arrival and worker durations in microseconds. Two
				// compound bursts seen while playing a paced 4K144 NVENC
				// GOP. Include the scheduling delay of the first slow Feed.
				var burst [][2]int
				switch tc.name {
				case "staggered":
					burst = [][2]int{
						{11034, 986}, {3494, 10025}, {6915, 1533}, {9855, 1947}, {3714, 1575},
						{6837, 463}, {6817, 704}, {6636, 1162}, {8683, 4322}, {6505, 6259},
						{6445, 2236}, {7294, 2709}, {15360, 20200}, {1175, 13149},
						{4300, 400}, {15600, 400}, {9000, 400}, {2800, 400},
					}
				case "cluster":
					burst = [][2]int{
						{9981, 664}, {11675, 14242}, {1459, 692}, {9268, 674}, {4212, 530},
						{5349, 415}, {7055, 652}, {7023, 533}, {7533, 9553}, {19788, 19400},
						{83, 15342}, {196, 22761}, {16800, 400}, {14800, 400},
						{10900, 400}, {6200, 400}, {8200, 400},
					}
				case "late second pause":
					burst = [][2]int{
						{12087, 10274}, {4405, 8470}, {11772, 2122}, {559, 824},
						{6114, 522}, {7204, 951}, {6377, 695}, {7125, 1145},
						{9012, 10586}, {9704, 2672}, {2534, 31938}, {8400, 400},
						{6600, 400}, {7700, 400}, {5600, 400},
					}
				case "late third pause":
					burst = [][2]int{
						{11267, 823}, {10543, 10262}, {13988, 1506}, {2566, 792}, {3776, 687},
						{6288, 481}, {7387, 1321}, {6853, 1771}, {7788, 1593}, {6575, 14116},
						{10081, 7020}, {19583, 39539}, {100, 400}, {16400, 400},
						{17100, 400}, {3100, 400}, {2700, 400},
					}
				case "jitter before pause":
					// Seven arrivals while a 42 ms call is in progress;
					// several marginal calls just consumed the full grant.
					burst = [][2]int{
						{9216, 6500}, {13995, 7500}, {6601, 5000}, {3977, 830}, {4827, 600},
						{4096, 700}, {16999, 5200}, {4477, 3800}, {6615, 4300}, {7153, 42300},
						{2100, 400}, {4095, 400}, {7743, 400}, {6231, 400}, {7233, 400}, {7683, 400}, {6224, 400},
					}
				case "two draining calls":
					burst = [][2]int{
						{7345, 16010}, {7760, 526}, {22187, 7099}, {10210, 898}, {11346, 36346},
						{2178, 18742}, {7390, 400}, {7084, 400}, {5637, 400}, {4067, 400}, {7689, 400},
						{4811, 400}, {14834, 400}, {4343, 400}, {979, 400},
					}
				case "late delivery before next packet":
					// A 53.725 ms worker was the last *completed* one at
					// an eviction in the HEVC trace. Model six arrivals
					// followed by a packet just after it starts draining.
					burst = [][2]int{
						{6944, 53725}, {6944, 400}, {6944, 400}, {6944, 400},
						{6944, 400}, {6944, 400}, {6944, 400}, {12136, 400},
					}
				case "sustained overload":
					for range 70 {
						burst = append(burst, [2]int{6944, 9600})
					}
				}
				const burstAt = 85
				q := make(chan sessionAccessUnit, l.queueCapacity(s.FPS))
				pics := readbackBurst(65500, "I"+strings.Repeat("P", 219)+"Z")
				var peak, decoded int
				var maxWait time.Duration
				done := make(chan struct{})
				go func() {
					defer close(done)
					var order desktopcore.Order
					for u := range q {
						if ok, _ := order.Accept(u.id, sessionHasIDR(u.data)); !ok {
							p.clear(l)
							continue
						}
						at := time.Now()
						p.begin(l, at, u.queuedAt)
						maxWait = max(maxWait, at.Sub(u.queuedAt))
						delay := 400 * time.Microsecond
						switch u.id {
						case pics[120].id:
							if tc.slow > 0 {
								delay = tc.slow
							}
						case pics[148].id:
							if tc.name == "measured with jitter" {
								delay = 3660 * time.Microsecond
							}
						case pics[151].id:
							delay = 31550 * time.Microsecond
						}
						if n := int(u.id - pics[burstAt].id); n < len(burst) {
							delay = time.Duration(burst[n][1]) * time.Microsecond
						}
						time.Sleep(delay)
						p.completed(l, s, at, delay, len(q), !tc.noTexture)
						decoded++
					}
				}()
				ix := 0
				err := l.readVideo(context.Background(), func(context.Context) ([]byte, error) {
					peak = max(peak, len(q))
					if ix == len(pics) {
						return nil, io.EOF
					}
					gap := time.Second / time.Duration(tc.fps)
					if n := ix - burstAt; n >= 0 && n < len(burst) {
						gap = time.Duration(burst[n][0]) * time.Microsecond
					}
					time.Sleep(gap)
					u := pics[ix]
					ix++
					return liveTestFragment(u.id, 0, 1, u.data), nil
				}, q)
				close(q)
				<-done
				if !errors.Is(err, io.EOF) {
					t.Fatal(err)
				}
				drops := l.receiver.TakePressureDrops()
				t.Logf("fifo peak=%d maxWait=%v accepted=%d/%d lost=%d", peak, maxWait, decoded, len(pics), drops)
				if tc.fail {
					if drops == 0 || decoded == len(pics) {
						t.Fatal("failed to bound a stalled or unproven decoder")
					}
				} else if peak <= liveQueueDepth || peak > sharedQueueDepth || decoded != len(pics) || drops != 0 || maxWait >= sharedQueueLease {
					t.Fatal("short driver interruption broke the reference chain")
				}
			})
		})
	}
}

// One slow Feed can outlive its original grant. Unlike the compound
// bursts above, a 65 ms interruption at 144 Hz puts the oldest AU over
// 50 ms behind. Exercise actual assembly and order with no recovery IDR.
func TestSessionReadbackSharedInFlight(t *testing.T) {
	for _, tc := range []struct {
		name  string
		fps   uint32
		delay time.Duration
		fail  bool
	}{
		{"release HEVC peak", 144, 65309 * time.Microsecond, false},
		{"120 Hz", 120, 66 * time.Millisecond, false},
		{"physically full", 165, 65 * time.Millisecond, true},
		{"stopped", 120, 82 * time.Millisecond, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				l, s := sharedTestLink(), readbackServer()
				defer l.gapTimer.Stop()
				s.FPS = tc.fps
				q := make(chan sessionAccessUnit, l.prepareVideoQueue(s, true))
				p := l.newSharedQueuePlan(s, true)
				pics := readbackBurst(65505, "I"+strings.Repeat("P", 63)+"Z")
				var peak, accepted int
				var maxWait time.Duration
				done := make(chan struct{})
				go func() {
					defer close(done)
					var order desktopcore.Order
					for u := range q {
						if ok, _ := order.Accept(u.id, sessionHasIDR(u.data)); !ok {
							p.clear(l)
							continue
						}
						start := time.Now()
						p.begin(l, start, u.queuedAt)
						maxWait = max(maxWait, start.Sub(u.queuedAt))
						delay := 400 * time.Microsecond
						if u.id == pics[30].id {
							delay = tc.delay
						}
						time.Sleep(delay)
						p.completed(l, s, start, delay, len(q), true)
						accepted++
					}
				}()
				i := 0
				err := l.readVideo(t.Context(), func(context.Context) ([]byte, error) {
					peak = max(peak, len(q))
					if i == len(pics) {
						return nil, io.EOF
					}
					time.Sleep(p.period)
					u := pics[i]
					i++
					return liveTestFragment(u.id, 0, 1, u.data), nil
				}, q)
				close(q)
				<-done
				drops := l.receiver.TakePressureDrops()
				t.Logf("peak=%d wait=%v accepted=%d/%d drops=%d", peak, maxWait, accepted, len(pics), drops)
				if !errors.Is(err, io.EOF) || peak > sharedQueueDepth || (drops > 0) != tc.fail || (accepted != len(pics)) != tc.fail {
					t.Fatal("unexpected bounded recovery")
				}
				if !tc.fail && (maxWait != tc.delay-p.period || peak != int(tc.delay/p.period)) {
					t.Fatal("delayed the decoder or did not exercise the expected peak")
				}
			})
		})
	}
}
