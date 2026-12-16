package host

import (
	"testing"
	"testing/synctest"
	"time"
)

// Both flags can describe a single DXGI acquisition: the dirty rectangle
// is small, but the complete NV12 surface matches the previous capture.
func tinyOverlapStream(t *testing.T) (streamPacing, time.Time, frameDamage, frameDamage) {
	t.Helper()
	at := time.Unix(1, 0)
	var p streamPacing
	p.start(true, false, false)
	if p.choose(at, true, false, frameDamage{}, false, true, false) != offerFrame || !p.written(p.latest) {
		t.Fatal("missing initial receipt")
	}
	patch := frameDamage{tiny: [4]int32{320, 180, 384, 204}}
	return p, at, patch, frameDamage{tiny: patch.tiny, identical: true}
}

func TestTinyRepaintFirstChange(t *testing.T) {
	for _, hz := range []int{30, 60, 120, 144, 165, 240} {
		p, start, changed, same := tinyOverlapStream(t)
		full := p
		for i := 1; i <= 2*hz; i++ {
			at := start.Add(time.Duration(i) * time.Second / time.Duration(hz))
			// Probe every onset, including a one-tick flash just after the
			// first suppressed repaint (tick 110 at 144 Hz).
			probe := p
			for j := i; j <= i+1; j++ {
				now := start.Add(time.Duration(j) * time.Second / time.Duration(hz))
				if probe.choose(now, true, false, changed, false, false, false) != offerFrame || !probe.written(probe.latest) {
					t.Fatalf("%d Hz: lost flash or return at tick %d (start %d)", hz, j, i)
				}
			}
			prev := p.latest
			got := p.choose(at, true, false, same, false, false, false)
			want := full.choose(at, true, false, frameDamage{identical: true}, false, false, false)
			if got != want || got == skipFrame && (p.pending || p.latest != prev) {
				t.Fatalf("%d Hz tick %d: tiny and full repaints diverged", hz, i)
			}
			if got == offerFrame && (!p.written(p.latest) || !full.written(full.latest)) {
				t.Fatal("unattributed repaint")
			}
		}
	}
}

func TestTinyRepaintStopPhases(t *testing.T) {
	for _, hz := range []int{30, 60, 120, 144, 165, 240} {
		p, start, changed, same := tinyOverlapStream(t)
		tick := func(i int) time.Time { return start.Add(time.Duration(i) * time.Second / time.Duration(hz)) }
		var worst time.Duration
		for i := 1; i < 3*hz; i++ {
			if p.choose(tick(i), true, false, changed, false, false, false) == offerFrame && !p.written(p.latest) {
				t.Fatal("unattributed change")
			}
			if i < 2*hz {
				continue
			}
			// Stop on every phase of a running patch, not just on an offer.
			q, owed, steady := p, p.pending, 0
			for j := 1; j <= 3*hz; j++ {
				at := tick(i + j)
				prev, offeredAt := q.latest, q.lastOffer
				choice := q.choose(at, true, false, same, false, false, false)
				if choice == skipFrame && (q.latest != prev || q.pending != owed || q.lastOffer != offeredAt) {
					t.Fatalf("%d Hz stop %d +%d: duplicate changed the tail", hz, i, j)
				}
				if choice == offerFrame {
					if owed {
						worst = max(worst, at.Sub(tick(i)))
						owed = false
					}
					if !q.written(q.latest) || q.pending {
						t.Fatal("tail not confirmed")
					}
					if j > hz {
						steady++
					}
				}
				if owed && at.Sub(tick(i)) >= stillPoll {
					t.Fatalf("%d Hz stop %d: repeated pixels postponed the tail past %v", hz, i, at.Sub(tick(i)))
				}
				if j >= hz && !q.repeating(at) {
					t.Fatalf("%d Hz stop %d +%d: identical pixels did not settle", hz, i, j)
				}
			}
			if steady < 3 || steady > 4 {
				t.Fatalf("%d Hz stop %d: %d offers in two settled seconds", hz, i, steady)
			}
		}
		if worst == 0 {
			t.Fatal("never exercised a deferred tail")
		}
		t.Logf("%d Hz: %d stop phases, longest wait for last pixels %v", hz, hz, worst)
	}
}

func TestTinyRepaintInterleaved(t *testing.T) {
	for _, hz := range []int{30, 60, 120, 144, 165, 240} {
		// num changes per den source ticks. Fractional periods exercise
		// e.g. 24 FPS on 60 Hz, which alternates two and three ticks.
		check := func(num, den int) {
			t.Helper()
			p, start, changed, same := tinyOverlapStream(t)
			sparse := time.Duration(den)*time.Second/time.Duration(hz*num) > stillGap
			offered := 0
			for i := 1; i <= 6*hz; i++ {
				at := start.Add(time.Duration(i) * time.Second / time.Duration(hz))
				d := same
				if i*num/den != (i-1)*num/den {
					d = changed
				}
				choice := p.choose(at, true, false, d, false, false, false)
				if choice == offerFrame {
					if !p.written(p.latest) {
						t.Fatal("bad receipt")
					}
					if i > 2*hz {
						offered++
					}
				} else if choice != skipFrame || sparse && !d.identical || at.Sub(start) < stillArm {
					t.Fatalf("%d Hz %d/%d: premature suppression at %d", hz, num, den, i)
				}
			}
			if !sparse && (offered < 16 || offered > 21 || p.repeating(start.Add(6*time.Second))) {
				t.Errorf("%d Hz %d/%d: %d offers in four seconds", hz, num, den, offered)
			}
			// Every sparse change must pass, but intermediate *unchanged*
			// acquisitions get at most the tiny refresh cadence. They are
			// not evidence for extending the periodic keyframe deadline.
			changes := 6*hz*num/den - 2*hz*num/den
			if sparse && (offered < changes || offered > changes+21) {
				t.Errorf("%d Hz %d/%d: %d offers for %d sparse changes", hz, num, den, offered, changes)
			}
			if hz == 60 && den == 30 {
				t.Logf("60 Hz, one change every 500 ms: %d offers for %d changes in 4s", offered, changes)
			}
			if den == 2 || num == 24 {
				t.Logf("%d Hz %d/%d: %.2f offers/s", hz, num, den, float64(offered)/4)
			}
		}
		for _, stride := range []int{2, 3, 6, 10, 15, 24, 30} {
			check(1, stride)
		}
		if hz >= 60 {
			check(24, hz)
		}
	}
}

// An asynchronous hardware MFT may return the previous submission. Repeated
// pixels can confirm an older submission with the same capture tag; they must
// not make a one-frame delay look like permanent lack of progress.
func TestTinyRepaintDelayedReceipt(t *testing.T) {
	for _, small := range []bool{false, true} {
		p, start, changed, same := tinyOverlapStream(t)
		if !small {
			same.tiny = [4]int32{}
		}
		prev := p.latest
		var offered int
		for i := 1; i <= 240; i++ {
			at := start.Add(time.Duration(i) * time.Second / 60)
			tag, owed := p.latest, p.pending
			switch p.choose(at, true, false, same, false, false, false) {
			case offerFrame:
				if owed && p.latest != tag {
					t.Fatalf("small=%t: identical submission displaced pending tag %d at tick %d", small, tag, i)
				}
				if !p.written(prev) {
					t.Fatal("delayed output rejected")
				}
				prev = p.latest
				if i > 120 {
					offered++
				}
			case skipFrame:
				if owed || p.pending || p.latest != tag || at.Sub(start) < stillArm {
					t.Fatal("unconfirmed output or initial refinement was throttled")
				}
			default:
				t.Fatal("unexpected replay")
			}
		}
		t.Logf("small=%t: %d offers in two settled seconds", small, offered)
		if offered < 4 || offered > 9 {
			t.Fatal("delayed outputs did not enter a bounded refresh cadence")
		}
		now := start.Add(4*time.Second + time.Millisecond)
		if p.choose(now, true, false, changed, false, false, false) != offerFrame ||
			p.latest == prev || !p.written(prev) || !p.pending {
			t.Fatal("a stale output acknowledged the first changed picture")
		}
		if p.choose(now.Add(stillPoll), false, true, frameDamage{}, false, false, false) != replayFrame ||
			!p.written(p.latest) || p.pending {
			t.Fatal("lost the delayed final change")
		}
	}
}

// Stop at the first coalesced change, before any attempt to encode it.
func deferredTinyOverlap(t *testing.T, stride int) (streamPacing, time.Time, frameDamage, frameDamage) {
	t.Helper()
	p, at, changed, same := tinyOverlapStream(t)
	for i := 0; i < 100; i++ {
		at = at.Add(10 * time.Millisecond)
		d := same
		if i%stride == 0 {
			d = changed
		}
		choice := p.choose(at, true, false, d, false, false, false)
		if choice == skipFrame && !d.identical && p.pending {
			return p, at, changed, same
		}
		if choice != offerFrame || !p.written(p.latest) {
			t.Fatalf("unexpected warmup result at tick %d", i)
		}
	}
	t.Fatal("no deferred change")
	return p, at, changed, same
}

func TestTinyRepaintDelayedReceiptKeyWait(t *testing.T) {
	for _, hardware := range []bool{true, false} {
		p, at, changed, same := tinyOverlapStream(t)
		if hardware {
			if p.useLegacyMFT(true) {
				t.Fatal("rejected hardware")
			}
		} else {
			p.useNVENC()
		}
		at = at.Add(10 * time.Millisecond)
		if p.choose(at, true, false, changed, false, false, false) != offerFrame {
			t.Fatal("missing change")
		}
		tag := p.latest
		at = at.Add(10 * time.Millisecond)
		if p.choose(at, true, false, same, false, false, false) != offerFrame || p.latest != tag {
			t.Fatal("missing delayed repaint")
		}
		pending := p
		if pending.captureWaitMS(false) != 32 || pending.choose(at.Add(stillPoll), false, true, frameDamage{}, false, false, false) != replayFrame {
			t.Fatal("probe swallowed an unconfirmed tail")
		}
		if !p.written(tag) || p.pending {
			t.Fatal("did not settle the same pixels")
		}
		// A loss report can arrive just after the capture wait starts.
		want := 200
		if hardware {
			want = int(stillPoll / time.Millisecond)
		}
		synctest.Test(t, func(t *testing.T) {
			if got := p.captureWaitMS(false); got != want {
				t.Fatalf("post-receipt wait=%d want %d", got, want)
			}
			key := p
			time.Sleep(time.Duration(want) * time.Millisecond)
			now := at.Add(time.Duration(want) * time.Millisecond)
			if key.choose(now, false, true, frameDamage{}, false, true, false) != replayFrame || key.captureWaitMS(false) != 200 {
				t.Fatal("missed key request or carried idle time past the replay")
			}
			if p.choose(now, false, true, frameDamage{}, false, false, false) != skipFrame {
				t.Fatal("created an idle frame")
			}
			if hardware {
				urgent, stalled := p, p
				rest := p.captureWaitMS(false)
				if rest != 200-want {
					t.Fatalf("split wait=%d+%d, want 200ms", want, rest)
				}
				// If the worker is late, even an explicit key must not
				// add another poll past the original deadline.
				time.Sleep(time.Duration(rest-1) * time.Millisecond)
				if urgent.captureWaitMS(true) != 1 {
					t.Fatal("known request extended the last millisecond")
				}
				time.Sleep(time.Millisecond)
				if p.choose(at.Add(200*time.Millisecond), false, true, frameDamage{}, false, false, false) != skipFrame {
					t.Fatal("idle remainder replayed a settled tag")
				}
				time.Sleep(time.Millisecond)
				if stalled.captureWaitMS(false) != 0 ||
					stalled.choose(at.Add(201*time.Millisecond), false, true, frameDamage{}, false, false, false) != skipFrame ||
					stalled.captureWaitMS(false) != 200 {
					t.Fatal("overdue probe did not return to idle after one nonblocking acquire")
				}
			}
			if p.captureWaitMS(false) != 200 || p.retries != 0 {
				t.Fatal("idle probe repeated or consumed a retry")
			}
		})
	}
}

// Keep the MFT one submission behind until a matching receipt settles
// an already armed burst, with both repaint timers based on real frames.
func settledTinyReceipt(t *testing.T) (streamPacing, time.Time, frameDamage, frameDamage) {
	t.Helper()
	p, at, changed, same := tinyOverlapStream(t)
	at = at.Add(10 * time.Millisecond)
	if p.useLegacyMFT(true) || p.choose(at, true, false, changed, false, false, false) != offerFrame || !p.written(p.latest) {
		t.Fatal("missing initial hardware change")
	}
	for range 200 {
		at = at.Add(10 * time.Millisecond)
		prev := p.latest
		if p.choose(at, true, false, same, false, false, false) == offerFrame {
			if !p.written(prev) {
				t.Fatal("unattributed repaint")
			}
			if prev == p.latest && p.repeating(at) {
				return p, at, changed, same
			}
		}
	}
	t.Fatal("never settled an armed repaint")
	return p, at, changed, same
}

func TestTinyRepaintReceiptProbeGap(t *testing.T) {
	base, at, changed, same := settledTinyReceipt(t)
	p := base
	if p.captureWaitMS(false) != 32 {
		t.Fatal("missing receipt probe")
	}
	wake := p
	if p.choose(at.Add(stillPoll), false, true, frameDamage{}, false, false, false) != skipFrame ||
		p.repeatSince != base.repeatSince || p.patchSince != base.patchSince || p.repeatAt != at {
		t.Fatal("probe reset or extended repaint evidence")
	}
	for _, gap := range []time.Duration{60 * time.Millisecond, stillGap, stillGap + time.Nanosecond} {
		plain, split := base, p
		now := at.Add(gap)
		want := plain.choose(now, true, false, same, false, false, false)
		got := split.choose(now, true, false, same, false, false, false)
		if got != want || split != plain || (got == skipFrame) != (gap <= stillGap) {
			t.Fatalf("gap %v: split=%d unsplit=%d", gap, got, want)
		}
	}
	if wake.choose(at.Add(stillPoll), false, true, frameDamage{}, true, false, false) != skipFrame ||
		wake.choose(at.Add(60*time.Millisecond), true, false, same, false, false, false) != offerFrame {
		t.Fatal("input during probe did not protect the next capture")
	}
	switched := p
	switched.newSource()
	switched.useLegacyMFT(true)
	if switched.captureWaitMS(false) != 200 {
		t.Fatal("probe crossed a source boundary")
	}
	if p.choose(at.Add(60*time.Millisecond), true, false, changed, false, false, false) != offerFrame {
		t.Fatal("probe suppressed a change")
	}
}

func TestTinyRepaintReceiptIdleBudget(t *testing.T) {
	base, at, _, _ := settledTinyReceipt(t)
	synctest.Test(t, func(t *testing.T) {
		for _, fps := range []int32{15, 30, 60, 144, 240} {
			for _, request := range []time.Duration{31 * time.Millisecond, 33 * time.Millisecond, 199 * time.Millisecond} {
				p := base
				var cadence captureCadence
				start := time.Now()
				for turn := 0; turn < 2; turn++ {
					// The worker reserves a slot before each acquisition and
					// samples the request again as soon as DXGI returns.
					time.Sleep(cadence.reserve(time.Now(), fps))
					known := time.Since(start) >= request
					wait := time.Duration(p.captureWaitMS(known)) * time.Millisecond
					if (turn == 0 || known) && wait != stillPoll {
						t.Fatalf("%d fps request %v: short wait %v", fps, request, wait)
					}
					time.Sleep(wait)
					elapsed := time.Since(start)
					due := elapsed >= request
					got := p.choose(at.Add(elapsed), false, true, frameDamage{}, false, due, false)
					if due {
						if got != replayFrame || elapsed > 200*time.Millisecond {
							t.Fatalf("%d fps request %v: choice %d at %v", fps, request, got, elapsed)
						}
						break
					}
					if turn != 0 || got != skipFrame {
						t.Fatalf("%d fps request %v: wrong idle phase at %v", fps, request, elapsed)
					}
				}
			}
		}
	})
}

func TestTinyRepaintOutstanding(t *testing.T) {
	p, at, changed, same := deferredTinyOverlap(t, 1)
	tag := p.latest
	if p.choose(at.Add(stillPoll/2), true, false, same, false, false, false) != skipFrame ||
		p.latest != tag || !p.pending || p.captureWaitMS(false) != 32 {
		t.Fatal("duplicate lost or retagged an unsent change")
	}
	for _, flags := range [][3]bool{{true, false, false}, {false, true, false}, {false, false, true}} {
		q := p
		if q.choose(at.Add(stillPoll-1), true, false, same, flags[0], flags[1], flags[2]) != offerFrame ||
			q.latest == tag || !q.written(tag) || !q.pending {
			t.Fatal("input/key did not bypass coalescing or stale receipt retired it", flags)
		}
	}
	key := p
	key.keyWritten()
	if !key.pending || key.latest != tag || !key.written(tag-1) || !key.pending ||
		key.choose(at.Add(stillPoll-1), true, false, changed, false, false, false) != offerFrame {
		t.Fatal("encoder-selected key lost the tail or retained an armed burst")
	}
	idle := p
	if idle.choose(at.Add(stillPoll), false, true, frameDamage{}, false, false, false) != replayFrame ||
		idle.latest != tag || !idle.written(tag) || idle.pending {
		t.Fatal("a skipped repaint moved the timeout deadline")
	}
	for _, age := range []time.Duration{stillPoll, stillPoll + time.Millisecond, stillGap + time.Millisecond} {
		now := at.Add(age)
		if p.choose(now, true, false, same, false, false, false) != offerFrame ||
			p.latest != tag || !p.written(tag-1) || !p.pending || p.repeating(now) {
			t.Fatalf("a delayed encoder lost the outstanding pixels at %v", age)
		}
	}
	if !p.written(tag) || p.pending || p.choose(at.Add(time.Second), false, true, frameDamage{}, false, false, true) != skipFrame {
		t.Fatal("confirmed tail produced an idle frame")
	}
}

// A short notification pulse changes twice in quick succession but its
// intervening background repaints are no less redundant than a blinking caret's.
func TestTinyRepaintSparsePulses(t *testing.T) {
	for _, hz := range []int{30, 60, 120, 144, 165, 240} {
		for _, width := range []int{1, 2, 3} {
			p, start, change, same := tinyOverlapStream(t)
			duplicates := 0
			for i := 1; i <= 4*hz; i++ {
				at := start.Add(time.Duration(i) * time.Second / time.Duration(hz))
				d := same
				if i == 1 || i%(hz/2) == 0 || i > hz/2 && i%(hz/2) == width {
					d = change
				}
				before := p.latest
				switch p.choose(at, true, false, d, false, false, false) {
				case skipFrame:
					if !d.identical || p.latest != before || p.pending {
						t.Fatalf("%d Hz width %d: lost change at %d", hz, width, i)
					}
				case offerFrame:
					if !p.written(p.latest) || p.pending {
						t.Fatal("unconfirmed submission")
					}
					if i > 2*hz && d.identical {
						duplicates++
					}
				default:
					t.Fatal("unexpected replay")
				}
				if p.repeating(at) {
					t.Fatal("short flashes are not evidence for extending the key interval")
				}
			}
			if duplicates > 11 {
				t.Fatalf("%d Hz width %d: %d duplicate offers in two settled seconds", hz, width, duplicates)
			}
		}
	}
}

func TestTinyRepaintRetryBudget(t *testing.T) {
	stalled, now, _, same := deferredTinyOverlap(t, 1)
	tag := stalled.latest
	for range maxTailRetries {
		now = now.Add(stillPoll)
		if stalled.choose(now, false, true, frameDamage{}, false, false, false) != replayFrame {
			t.Fatal("missing timeout replay")
		}
		now = now.Add(time.Millisecond)
		if stalled.choose(now, true, false, same, false, false, false) != offerFrame || stalled.latest != tag {
			t.Fatal("missing fresh offer of the stalled image")
		}
		if stalled.flush(now.Add(stillPoll-1), false) {
			t.Fatal("retried before a full poll after the fresh offer")
		}
	}
	if stalled.choose(now.Add(stillPoll), false, true, frameDamage{}, false, false, false) != recoverFrame || stalled.tracking() {
		t.Fatal("identical repaints replenished an unconfirmed tail's retry budget")
	}
}

func TestTinyRepaintInterleavedTail(t *testing.T) {
	// Real changes every 60 ms, duplicate acquisitions every 10 ms.
	p, at, changed, same := deferredTinyOverlap(t, 6)
	tag := p.latest
	idle := p
	if idle.choose(at.Add(stillPoll), false, true, frameDamage{}, false, false, false) != replayFrame {
		t.Fatal("animation cadence delayed a real capture timeout")
	}
	if p.choose(at.Add(stillPoll), true, false, same, false, false, false) != skipFrame ||
		p.choose(at.Add(60*time.Millisecond), true, false, same, false, false, false) != offerFrame ||
		p.latest != tag || !p.written(tag) || p.pending {
		t.Fatal("interleaved tail must be offered when the expected change is missing")
	}
	// Repainting the stopped pixels must not bridge the gap between two
	// bursts. This change is >100 ms after the last change, not the offer.
	if p.choose(at.Add(stillGap+1), true, false, changed, false, false, false) != offerFrame ||
		p.latest == tag || !p.written(tag) || !p.pending {
		t.Fatal("first change inherited a stale burst or its receipt")
	}
}
