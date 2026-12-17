package main

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"opengv/internal/media"
)

func TestSessionReadbackSteadyGuards(t *testing.T) {
	now := time.Unix(100, 0)
	const age = 2 * time.Second / 144
	for _, tc := range []struct {
		name   string
		change func(*readbackPlan, *sessionAccessUnit, *liveKeyframeBudget, *int)
		want   bool
	}{
		{"eligible", nil, true},
		{"below pressure", func(_ *readbackPlan, _ *sessionAccessUnit, _ *liveKeyframeBudget, n *int) { *n = 1 }, false},
		{"too young", func(_ *readbackPlan, u *sessionAccessUnit, _ *liveKeyframeBudget, _ *int) {
			u.queuedAt = u.queuedAt.Add(age/2 + 2)
		}, false},
		{"no clock", func(_ *readbackPlan, u *sessionAccessUnit, _ *liveKeyframeBudget, _ *int) { u.queuedAt = time.Time{} }, false},
		{"reordered", func(_ *readbackPlan, u *sessionAccessUnit, _ *liveKeyframeBudget, _ *int) { u.held = time.Microsecond }, false},
		{"stalled", func(r *readbackPlan, _ *sessionAccessUnit, _ *liveKeyframeBudget, _ *int) {
			r.recent = now.Add(-41 * time.Millisecond)
		}, false},
		{"future", func(r *readbackPlan, _ *sessionAccessUnit, _ *liveKeyframeBudget, _ *int) { r.recent = now.Add(1) }, false},
		{"recovering", func(_ *readbackPlan, _ *sessionAccessUnit, b *liveKeyframeBudget, _ *int) { b.pictures-- }, false},
		{"cold", func(r *readbackPlan, _ *sessionAccessUnit, _ *liveKeyframeBudget, _ *int) { r.until = now.Add(1) }, false},
		{"disabled", func(r *readbackPlan, _ *sessionAccessUnit, _ *liveKeyframeBudget, _ *int) { *r = readbackPlan{} }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := readbackPlan{minAge: age, until: now, recent: now.Add(-time.Millisecond)}
			b := liveKeyframeBudget{last: now.Add(-100 * time.Millisecond), pictures: fastRecoveryPictures}
			u := sessionAccessUnit{queuedAt: now.Add(-age)}
			n := liveQueueDepth - 1
			if tc.change != nil {
				tc.change(&r, &u, &b, &n)
			}
			if got := r.admit(now, u, n, b); got != tc.want {
				t.Fatalf("admitted=%t", got)
			}
		})
	}
}

func TestSessionReadbackSteadyCredits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const age = 2 * time.Second / 144
		r := readbackPlan{minAge: age, until: time.Now(), recent: time.Now()}
		var pairs, submitted int
		decode := func(u sessionAccessUnit, part readbackPart) error {
			if part == readHead {
				pairs++
			}
			submitted++
			return nil
		}
		burst := func(want int, held bool) {
			v := readbackBurst(65534, "IABC")[1:]
			if held {
				v[1].held = time.Microsecond
			}
			q := readbackQueue(v[1:])
			before := submitted
			b := liveKeyframeBudget{pictures: fastRecoveryPictures}
			if err := r.dispatch(time.Now(), v[0], q, b, 0, decode); err != nil {
				t.Fatal(err)
			}
			if pairs != want || submitted-before+len(q) != 3 {
				t.Fatalf("pairs=%d want=%d; lost a unit?", pairs, want)
			}
		}
		burst(0, true)
		for i := 1; i <= readbackBurstLimit+1; i++ {
			burst(min(i, readbackBurstLimit), false)
		}
		time.Sleep(2*age - 1)
		burst(readbackBurstLimit, false)
		time.Sleep(1)
		burst(readbackBurstLimit+1, false)
		burst(readbackBurstLimit+1, false)
	})
}

func TestSessionReadbackProgressExpires(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &liveLink{started: time.Now()}
		if l.readbackQueueLimit(3) != liveQueueDepth {
			t.Fatal("no evidence")
		}
		l.readbackUntil.Store(int64(readbackProgress))
		time.Sleep(readbackProgress - 1)
		if l.readbackQueueLimit(3) != liveQueueDepth+2 {
			t.Fatal("missing temporary room for a pair")
		}
		time.Sleep(1)
		if l.readbackQueueLimit(3) != liveQueueDepth {
			t.Fatal("stalled decoder retained extra slots")
		}
	})
}

func TestSessionReadbackProgressRequiresEvidence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &liveLink{started: time.Now(), presenter: &livePresenter{}}
		var p readbackPlan
		progress := func() {
			p.completed(l, readbackServer(), readNormally, media.ReadbackPlain, 1, time.Time{}, time.Now(), true, 0)
		}
		progress()
		until := l.readbackUntil.Load()
		if until != int64(readbackProgress) {
			t.Fatal("stable readback did not earn a lease")
		}
		time.Sleep(10 * time.Millisecond)
		l.presenter.mu.Lock()
		progress()
		l.presenter.mu.Unlock()
		if l.readbackUntil.Load() != until {
			t.Fatal("a busy UI renewed or cancelled a valid lease")
		}
		p.completed(l, readbackServer(), readHead, media.ReadbackHeld, 0, time.Time{}, time.Now(), true, 0)
		if l.readbackUntil.Load() != until {
			t.Fatal("held predecessor counted as progress or failure")
		}
		p.completed(l, readbackServer(), readNext, media.ReadbackTail, 1, time.Time{}, time.Now(), false, 0)
		if l.readbackUntil.Load() != 0 {
			t.Fatal("uncertain successor retained extra slots")
		}
		progress()
		l.presenter.model.quality.appliedFPS = 60
		progress()
		if l.readbackUntil.Load() != 0 {
			t.Fatal("settings change did not revoke the lease")
		}
		l.presenter.model.quality.appliedFPS = 144
		progress()
		p.completed(l, readbackServer(), readNormally, media.ReadbackPlain, 0, time.Time{}, time.Now(), false, 0)
		if l.readbackUntil.Load() != 0 {
			t.Fatal("an ordinary AU without output retained extra slots")
		}
	})
}

func TestSessionReadbackSpikeExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &liveLink{started: time.Now(), presenter: &livePresenter{}}
		p := readbackPlan{proven: true}
		progress := func(n int) {
			p.completed(l, readbackServer(), readNormally, media.ReadbackPlain, 1, time.Time{}, time.Now(), true, n)
		}
		progress(0)
		for i := 0; i < 10; i++ {
			if l.readbackSpare.Load() != 0 {
				t.Fatal("reserved slots before a full quiet window")
			}
			time.Sleep(readbackQuiet / 10)
			progress(1)
		}
		reserve := l.readbackSpare.Load()
		if reserve != int64(readbackQuiet+readbackSpike) {
			t.Fatal("quiet stream did not earn spike protection")
		}
		time.Sleep(readbackSpike - 1)
		if l.readbackQueueLimit(5) != readbackRegular+readbackBurstLimit {
			t.Fatal("unexpected spike cap")
		}
		time.Sleep(1)
		if l.readbackQueueLimit(7) != liveQueueDepth {
			t.Fatal("silent worker continued borrowing slots")
		}
		l.receiver.QueueLimit = 9
		progress(7)
		l.receiver.QueueLimit = l.readbackQueueLimit(6)
		if l.receiver.QueueLimit != 7 || l.readbackQueueLimit(7) != 7 || l.readbackSpare.Load() != reserve {
			t.Fatal("drain time regrew or renewed the reserve")
		}
		time.Sleep(readbackDrain)
		if l.readbackQueueLimit(7) != readbackRegular {
			t.Fatal("spike drain lasted too long")
		}
		l.clearReadbackRoom()
		if l.readbackQueueLimit(7) != liveQueueDepth || l.readbackSpare.Load() != 0 {
			t.Fatal("recovery left stale evidence behind")
		}
	})
}

func TestSessionReadbackSpikeMustRearm(t *testing.T) {
	for _, reason := range []string{"drained", "revoked", "unproven"} {
		t.Run(reason, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				l := &liveLink{started: time.Now(), presenter: &livePresenter{}}
				p := readbackPlan{proven: true}
				progress := func(n int) {
					p.completed(l, readbackServer(), readNormally, media.ReadbackPlain, 1, time.Time{}, time.Now(), true, n)
				}
				progress(0)
				for range 10 {
					time.Sleep(readbackQuiet / 10)
					progress(0)
				}
				if l.readbackQueueLimit(5) <= readbackRegular {
					t.Fatal("stream did not arm")
				}
				switch reason {
				case "drained":
					progress(6)
				case "revoked":
					l.clearReadbackRoom()
				case "unproven":
					p.completed(l, readbackServer(), readNext, media.ReadbackBoth, 2, time.Time{}, time.Now(), true, 3)
				}
				progress(0)
				for range 10 {
					if l.readbackQueueLimit(5) != readbackRegular {
						t.Fatal("spare was reused without a new quiet interval")
					}
					time.Sleep(readbackQuiet / 10)
					progress(1)
				}
				if armed := l.readbackQueueLimit(5) > readbackRegular; armed != (reason != "unproven") {
					t.Fatalf("rearmed=%t after %s", armed, reason)
				}
			})
		})
	}
}

func TestSessionReadbackAdaptiveEvidence(t *testing.T) {
	var stats liveDecodeStats
	for range 4 {
		stats.recordFeed(1, 0, sessionAccessUnit{}, time.Time{}, coldMerge)
	}
	for range 12 {
		stats.recordFeed(1, 0, sessionAccessUnit{}, time.Time{}, pressureMerge)
	}
	_, _, d := stats.sample()
	if d.merged != 16 || d.steady != 12 || d.readbackBusy(100) || !d.readbackBusy(96) || d.readbackBusy(29) {
		t.Fatalf("cold or sparse merges entered adaptation: %+v", d)
	}
	if _, _, next := stats.sample(); next.merged != 0 || next.steady != 0 {
		t.Fatal("merge credit carried to next sample")
	}
}

// A decoder which needs 8ms per CPU output cannot keep up with 144 Hz.
// Retaining one GPU picture costs 1ms. Run the real FIFO, Order and worker
// on a virtual clock: no hardware, wall-time sleep or scheduler assumptions.
type pressureDecoder struct{ *readbackDecoder }

func (d *pressureDecoder) Feed(au []byte) {
	d.submit(au, "", readbackReply{delay: 8 * time.Millisecond})
}

func checkReadbackPressureRecovery(t *testing.T, r *decodeRig, d *readbackDecoder, pressureAt time.Time, lastID uint16) {
	t.Helper()
	// These rigs have no measured RTT for a fast retry. A CtrlKeyframe
	// has only a uint32 type; keyframesOnly checks every type and the tail.
	requests := len(r.wire.snapshot()) / 4
	limit := 1 + int(time.Since(pressureAt)/liveDisplayIDRInterval)
	if requests < 1 || requests > limit {
		t.Fatalf("pressure recovery sent %d requests, want 1..%d", requests, limit)
	}
	r.wire.keyframesOnly(t, requests)

	// Use the same receiver and worker. The new IDR must reach the fake
	// presenter and stop retries on its own, then a dependent must follow.
	calls, shown := slices.Clone(d.calls), d.shown
	const tags = "KL"
	for i, u := range readbackBurst(lastID+1, tags) {
		r.receive(t, liveTestFragment(u.id, 0, 1, u.data))
		decoderTicks(2)
		calls = append(calls, string(tags[i]))
		d.check(t, r, calls, shown+tags[:i+1], 0)
		r.wire.keyframesOnly(t, requests)
	}
}

func TestSessionReadbackSteadyProtectsReferences(t *testing.T) {
	for _, mode := range []string{"forced", "shared", "software", "quality change"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := &pressureDecoder{newReadbackDecoder()}
				d.head = readbackReply{result: media.ReadbackHeld, delay: time.Millisecond}
				d.next = readbackReply{result: media.ReadbackReplaced, delay: 8 * time.Millisecond}
				if mode == "software" {
					d.path = "system-memory"
				}
				open := func(int, int, int, bool) (liveVideoDecoder, error) { return d, nil }
				q := make(chan sessionAccessUnit, liveQueueDepth)
				r := startDecodeRigForServer(readbackServer(), q, false, false, true, open, d.setup, func(l *liveLink) {
					l.presenter.allowGPU = mode == "shared"
					if mode == "quality change" {
						l.presenter.model.quality.appliedFPS = 60
					}
				})
				defer r.cancel()
				units := readbackBurst(65530, "I"+strings.Repeat("P", 142)+"Z")
				r.receive(t, liveTestFragment(units[0].id, 0, 1, units[0].data))
				time.Sleep(time.Second)
				r.wire.keyframesOnly(t, 0)
				pressureAt := time.Now()
				for _, u := range units[1:] {
					r.receive(t, liveTestFragment(u.id, 0, 1, u.data))
					time.Sleep(time.Second / 144)
				}
				time.Sleep(50 * time.Millisecond)
				synctest.Wait()
				n, _, s := r.link.decodeStats.sample()
				drops := r.link.receiver.TakePressureDrops()
				if mode != "forced" {
					if drops == 0 || s.merged != 0 {
						t.Fatalf("missing control pressure: drops=%d stats=%+v", drops, s)
					}
					checkReadbackPressureRecovery(t, r, d.readbackDecoder, pressureAt, units[len(units)-1].id)
					return
				}
				if drops != 0 || d.feeds != len(units) || n+s.steady != uint64(len(units)) || s.steady == 0 || s.merged != s.steady ||
					s.steady > readbackBurstLimit+36 || !strings.HasSuffix(d.shown, "Z") || d.private || d.borrowed || d.ready {
					t.Fatalf("lost reference or last picture: drops=%d feeds=%d pictures=%d sample=%+v shown=%q", drops, d.feeds, n, s, d.shown)
				}
				r.wire.keyframesOnly(t, 0)
				decoderTicks(4)
				r.wire.keyframesOnly(t, 0)
			})
		})
	}
}

// Real loopback on a busy GPU occasionally took 54 ms inside one Feed.
// Use a single long-lived producer so its startup deadline, FIFO depth
// and expiry behave just like a session (not one new reader per packet).
type spikeDecoder struct {
	*readbackDecoder
	stall time.Duration
}

func (d *spikeDecoder) Feed(au []byte) {
	delay := 6 * time.Millisecond
	if au[len(au)-1] == 'S' {
		delay = d.stall
	}
	d.submit(au, "", readbackReply{delay: delay})
}

func TestSessionReadbackSingleSpike(t *testing.T) {
	for _, mode := range []string{"recoverable", "no proof", "stalled", "repeated"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := &spikeDecoder{newReadbackDecoder(), 55 * time.Millisecond}
				if mode == "stalled" {
					d.stall = 95 * time.Millisecond
				}
				if mode != "no proof" {
					d.firstFeedDelay = 32 * time.Millisecond
				}
				d.head = readbackReply{result: media.ReadbackHeld, delay: time.Millisecond}
				d.next = readbackReply{result: media.ReadbackReplaced, delay: 6 * time.Millisecond}
				open := func(int, int, int, bool) (liveVideoDecoder, error) { return d, nil }
				s := readbackServer()
				tmp := liveLink{decoderReady: make(chan struct{})}
				q := make(chan sessionAccessUnit, tmp.queueCapacity(s.FPS))
				r := startDecodeRigForServer(s, q, false, false, true, open, d.setup, func(l *liveLink) {
					l.started = time.Now()
				})
				defer r.cancel()
				warmup := "I" + strings.Repeat("P", 210)
				data := warmup + "S" + strings.Repeat("P", 96) + "Z"
				if mode == "repeated" {
					data = strings.Replace(data, "S"+strings.Repeat("P", 20), "S"+strings.Repeat("P", 19)+"S", 1)
				}
				units := readbackBurst(65530, data)
				var pressureAt time.Time
				i, peak := 0, 0
				err := r.link.readVideo(context.Background(), func(context.Context) ([]byte, error) {
					if i == len(warmup) {
						r.wire.keyframesOnly(t, 0)
						pressureAt = time.Now()
					}
					if i >= len(warmup) {
						peak = max(peak, len(q))
					}
					if i == len(units) {
						return nil, io.EOF
					}
					time.Sleep(time.Second / 144)
					u := units[i]
					i++
					return liveTestFragment(u.id, 0, 1, u.data), nil
				}, q)
				if !errors.Is(err, io.EOF) {
					t.Fatal(err)
				}
				time.Sleep(100 * time.Millisecond)
				synctest.Wait()
				n, _, stats := r.link.decodeStats.sample()
				drops := r.link.receiver.TakePressureDrops()
				t.Logf("peak=%d drops=%d feeds=%d merges=%d steady=%d maxwait=%v", peak, drops, d.feeds, stats.merged, stats.steady, stats.queueMax)
				if mode != "recoverable" {
					if drops == 0 {
						t.Fatal("indefinite, repeated, or unproven readback retained a long backlog")
					}
					checkReadbackPressureRecovery(t, r, d.readbackDecoder, pressureAt, units[len(units)-1].id)
					return
				}
				if drops != 0 || d.feeds != len(units) || n+stats.merged != uint64(len(units)) ||
					stats.steady == 0 || stats.queueMax >= 60*time.Millisecond || !strings.HasSuffix(d.shown, "Z") {
					t.Fatal("a single bounded spike lost the reference chain or delayed the tail")
				}
				r.wire.keyframesOnly(t, 0)
			})
		})
	}
}

// A driver may have several moderately slow copies in a row. Verify that
// a proven decoder can borrow at most two future refills, that an invalid
// successor costs nothing, and that subsequent normal pairs repay the debt.
func TestSessionReadbackNearFullCredit(t *testing.T) {
	now := time.Unix(100, 0)
	const age = 2 * time.Second / 144
	b := liveKeyframeBudget{pictures: fastRecoveryPictures}
	p := readbackPlan{minAge: age, until: now.Add(-time.Second), refill: now, recent: now, proven: true}
	u := sessionAccessUnit{queuedAt: now.Add(-2 * age)}
	if p.admit(now, u, 2, b) || p.admit(now, sessionAccessUnit{queuedAt: now.Add(-age)}, 3, b) {
		t.Fatal("ordinary queue spent future credits")
	}
	p.proven = false
	if p.admit(now, u, 3, b) {
		t.Fatal("unproven driver borrowed credit")
	}
	p.proven = true
	spend := func(held bool) int {
		v := readbackBurst(65534, "IABCD")[1:]
		for i := range v {
			v[i].queuedAt = u.queuedAt
		}
		if held {
			v[1].reordered = true
		}
		pairs := 0
		if err := p.dispatch(now, v[0], readbackQueue(v[1:]), b, 0, func(_ sessionAccessUnit, part readbackPart) error {
			if part == readHead {
				pairs++
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return pairs
	}
	if spend(true) != 0 || p.credits != 0 || spend(false) != 1 || spend(false) != 1 || spend(false) != 0 || p.credits != -2 {
		t.Fatalf("bad emergency allowance: %d", p.credits)
	}
	for i := 1; i <= 3; i++ {
		at := now.Add(time.Duration(i) * 2 * age)
		p.recent = at
		if p.admit(at, u, 2, b) != (i == 3) || p.credits != i-2 {
			t.Fatalf("normal refill %d: %d", i, p.credits)
		}
	}
	p.refill = now
	p.credits = -2
	at := now.Add(8 * age)
	p.recent = at
	if !p.admit(at, u, 2, b) || p.credits != 2 {
		t.Fatal("idle refill ignored debt")
	}
}

type copyWaveDecoder struct {
	*readbackDecoder
	slow time.Duration
}

func (d *copyWaveDecoder) cost(a []byte) time.Duration {
	if a[len(a)-1] == 'S' {
		return d.slow
	}
	return 5 * time.Millisecond
}
func (d *copyWaveDecoder) Feed(a []byte) { d.submit(a, "", readbackReply{delay: d.cost(a)}) }
func (d *copyWaveDecoder) FeedReadbackPair(a []byte, head bool) media.ReadbackResult {
	if head {
		return d.submit(a, "head:", readbackReply{result: media.ReadbackHeld, delay: 500 * time.Microsecond})
	}
	return d.submit(a, "next:", readbackReply{result: media.ReadbackReplaced, delay: d.cost(a)})
}

// Script a wave of 12–13 ms worker costs like those seen during UHD
// readback. This is virtual time, not a claim about a particular driver.
func TestSessionReadbackCopyWave(t *testing.T) {
	for _, tc := range []struct {
		name        string
		fps         uint32
		slow, count int
		overload    bool
	}{
		{"144", 144, 13, 32, false},
		{"165", 165, 12, 28, false},
		{"sustained overload", 144, 14, 90, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := &copyWaveDecoder{newReadbackDecoder(), time.Duration(tc.slow) * time.Millisecond}
				d.firstFeedDelay = 32 * time.Millisecond
				open := func(int, int, int, bool) (liveVideoDecoder, error) { return d, nil }
				s := readbackServer()
				s.FPS = tc.fps
				tmp := liveLink{decoderReady: make(chan struct{})}
				q := make(chan sessionAccessUnit, tmp.queueCapacity(s.FPS))
				r := startDecodeRigForServer(s, q, false, false, true, open, d.setup, func(l *liveLink) { l.started = time.Now() })
				defer r.cancel()
				warmup := "I" + strings.Repeat("P", 210)
				units := readbackBurst(65420, warmup+strings.Repeat("S", tc.count)+strings.Repeat("P", 96)+"Z")
				var pressureAt time.Time
				i := 0
				err := r.link.readVideo(context.Background(), func(context.Context) ([]byte, error) {
					if i == len(warmup) {
						r.wire.keyframesOnly(t, 0)
						pressureAt = time.Now()
					}
					if i == len(units) {
						return nil, io.EOF
					}
					time.Sleep(time.Second / time.Duration(tc.fps))
					u := units[i]
					i++
					return liveTestFragment(u.id, 0, 1, u.data), nil
				}, q)
				if !errors.Is(err, io.EOF) {
					t.Fatal(err)
				}
				time.Sleep(100 * time.Millisecond)
				synctest.Wait()
				n, _, stats := r.link.decodeStats.sample()
				drops := r.link.receiver.TakePressureDrops()
				t.Logf("drops=%d feeds=%d merges=%d steady=%d maxwait=%v", drops, d.feeds, stats.merged, stats.steady, stats.queueMax)
				if tc.overload {
					if drops == 0 {
						t.Fatal("unbounded queue under sustained overload")
					}
					checkReadbackPressureRecovery(t, r, d.readbackDecoder, pressureAt, units[len(units)-1].id)
					return
				}
				if drops != 0 || d.feeds != len(units) || n+stats.merged != uint64(len(units)) || stats.queueMax >= 40*time.Millisecond || !strings.HasSuffix(d.shown, "Z") {
					t.Fatal("bounded slow copies lost the reference chain or delayed the final picture")
				}
				r.wire.keyframesOnly(t, 0)
			})
		})
	}
}
