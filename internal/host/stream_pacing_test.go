package host

import (
	"testing"
	"time"
)

func primeStream(t *testing.T) (streamPacing, time.Time) {
	t.Helper()
	p := streamPacing{enabled: true}
	start := time.Unix(1, 0)
	for i := 0; i < 100; i++ {
		now := start.Add(time.Duration(i) * 16 * time.Millisecond)
		if p.choose(now, true, false, frameDamage{tiny: tinyFixture}, false, false, false) == skipFrame {
			if now.Sub(start) < stillArm {
				t.Fatal("early coalescing")
			}
			return p, now
		}
		p.written(p.latest)
	}
	t.Fatal("confirmed stream never coalesced")
	return p, start
}

func TestPreviewSoftwareMFTUsesLegacyCadence(t *testing.T) {
	var p streamPacing
	p.enabled = true
	at := time.Unix(1, 0)
	if p.choose(at, true, false, frameDamage{tiny: tinyFixture}, false, true, false) != offerFrame || !p.useLegacyMFT(false) || p.enabled || p.pending {
		t.Fatal("software MFT did not revert on its first submission")
	}
	for i := 0; i < 160; i++ {
		at = at.Add(16 * time.Millisecond)
		if p.choose(at, true, false, frameDamage{tiny: tinyFixture}, false, false, false) != offerFrame {
			t.Fatal("software stream was coalesced")
		}
	}
	if p.choose(at.Add(time.Second), false, true, frameDamage{tiny: tinyFixture}, false, false, true) != skipFrame {
		t.Fatal("software idle fabricated a frame")
	}
	p.enabled = true
	if p.useLegacyMFT(true) || !p.enabled {
		t.Fatal("hardware MF eligibility lost")
	}
}

func TestPreviewDefaultTailEligibility(t *testing.T) {
	var p streamPacing
	p.start(false, true, false)
	if p.tracking() {
		t.Fatal("watch-only stream opted into tracking")
	}
	p.start(false, false, true)
	if p.tracking() {
		t.Fatal("browser invitation opted into tracking")
	}
	p.start(false, false, false)
	at := time.Unix(1, 0)
	if p.enabled || p.choose(at, true, false, frameDamage{tiny: tinyFixture}, true, false, false) != offerFrame || !p.pending {
		t.Fatal("default stream must track, not coalesce, the first capture")
	}
	soft, nv, unknown := p, p, p
	nv.useNVENC()
	if !soft.useLegacyMFT(false) || soft.tracking() || soft.pending || nv.tracking() || nv.pending {
		t.Fatal("software MFT or default NVENC retained a tail")
	}
	if unknown.written(0) || unknown.tracking() || unknown.pending {
		t.Fatal("unattributed output kept default tracking active")
	}
	if p.useLegacyMFT(true) || !p.tracking() {
		t.Fatal("hardware MFT lost its tail")
	}
	for i := 1; i <= maxTailRetries; i++ {
		at = at.Add(stillPoll)
		if p.choose(at, false, true, frameDamage{}, false, false, false) != replayFrame {
			t.Fatal("empty output lost the tail")
		}
	}
	if p.choose(at.Add(stillPoll), false, true, frameDamage{}, false, false, false) != recoverFrame || p.tracking() || p.pending {
		t.Fatal("unconfirmed default tail did not return to legacy cadence")
	}
	p.start(true, false, false)
	p.useNVENC()
	if !p.enabled || p.verified || p.written(0) || p.tracking() {
		t.Fatal("NVENC must qualify on attributable output alone")
	}
	for _, session := range [][2]bool{{true, false}, {false, true}, {true, true}} {
		p.start(true, session[0], session[1])
		if p.tracking() {
			t.Fatal("watch-only or web stream opted into coalescing")
		}
	}
}

func TestPreviewMixedBatchKeepsHardwareTail(t *testing.T) {
	for _, preferred := range []bool{false, true} {
		var p streamPacing
		p.start(preferred, false, false)
		at := time.Unix(1, 0)
		fresh := func(force bool) uint64 {
			at = at.Add(16 * time.Millisecond)
			if p.choose(at, true, false, frameDamage{tiny: tinyFixture}, false, force, false) != offerFrame ||
				p.useLegacyMFT(true) || !p.pending {
				t.Fatal("lost hardware submission")
			}
			return p.latest
		}
		fresh(true)
		fresh(false)
		// A and B emerged in a single batch. It proves neither picture.
		if p.written(0) || p.enabled || p.verified || !p.pending {
			t.Fatal("mixed batch should request one clean key, not cancel the tail")
		}
		c := fresh(true)
		d := fresh(true)
		// D caused the MFT to return C's IDR. The request is now
		// fulfilled, but the last actual update D is still in flight.
		p.keyWritten()
		if c == d || !p.written(c) || !p.pending || p.enabled {
			t.Fatal("the delayed key retired a different capture")
		}
		missing := p
		at = at.Add(stillPoll)
		if p.choose(at, false, true, frameDamage{}, false, false, false) != replayFrame {
			t.Fatal("no replay for final update")
		}
		p.cached(at)
		if p.latest != d || !p.written(d) || p.pending || p.enabled || p.captureWaitMS(false) != 200 ||
			p.choose(at.Add(time.Second), false, true, frameDamage{}, false, false, false) != skipFrame {
			t.Fatal("late D did not settle or re-enabled coalescing")
		}
		// An encoder which never recovers attribution must not cause an
		// IDR storm or unlimited retries on a still desktop.
		for i := 0; i < maxTailRetries; i++ {
			if missing.choose(at, false, true, frameDamage{}, false, false, false) != replayFrame {
				t.Fatal("early timeout")
			}
			missing.cached(at)
			if !missing.written(0) || !missing.pending || missing.verified || missing.enabled {
				t.Fatal("another unknown output bought credit or requested more keys")
			}
			at = at.Add(stillPoll)
		}
		if missing.choose(at, false, true, frameDamage{}, false, false, false) != recoverFrame ||
			missing.tracking() || missing.pending || missing.captureWaitMS(false) != 200 {
			t.Fatal("missing timestamps must eventually revert to legacy cadence")
		}
	}
}

func TestPreviewRecoveryWaitIsBounded(t *testing.T) {
	var p streamPacing
	p.start(false, false, false)
	at := time.Unix(1, 0)
	if p.captureWaitMS(true) != 200 {
		t.Fatal("polled before the first capture")
	}
	p.choose(at, true, false, frameDamage{tiny: tinyFixture}, false, false, false)
	p.written(p.latest)
	if p.captureWaitMS(false) != 200 || p.captureWaitMS(true) != 32 {
		t.Fatal("only a known key request should shorten the idle wait")
	}
	for range maxTailRetries {
		at = at.Add(stillPoll)
		if p.choose(at, false, true, frameDamage{}, false, true, false) != replayFrame || p.pending {
			t.Fatal("an explicit key request manufactured a tail")
		}
	}
	if p.captureWaitMS(true) != 200 || !p.tracking() {
		t.Fatal("stalled key request should back off, not disable tracking")
	}
}

func TestPreviewCachedKeyAfterEncoderRestart(t *testing.T) {
	for _, preferred := range []bool{false, true} {
		var p streamPacing
		p.start(preferred, false, false)
		at := time.Unix(1, 0)
		p.choose(at, true, false, frameDamage{tiny: tinyFixture}, false, false, false)
		old := p.latest
		p.written(old)
		p.newSource()
		at = at.Add(stillPoll)
		if p.choose(at, false, true, frameDamage{}, false, true, false) != replayFrame || p.pending || p.latest != old {
			t.Fatal("an IDR request alone cannot prove a cache hit")
		}
		p.cached(at)
		id := p.latest
		if id == 0 || id == old || !p.pending || p.verified {
			t.Fatal("cached picture reused the old encoder's tag or receipt")
		}
		at = at.Add(stillPoll)
		if p.choose(at, false, true, frameDamage{}, false, true, false) != replayFrame {
			t.Fatal("buffered IDR stalled")
		}
		p.cached(at)
		if p.latest != id || !p.written(id) || p.pending || !p.verified {
			t.Fatal("replayed IDR did not confirm the cached picture")
		}
	}
}

func TestPreviewAdmissionAndIdle(t *testing.T) {
	for _, v := range []bool{false, true} {
		if got := stillPreviewEnabled(v, false); got != v || stillPreviewEnabled(v, true) {
			t.Fatalf("gate %t", v)
		}
	}
	now := time.Now()
	for _, en := range []bool{false, true} {
		p := streamPacing{enabled: en}
		if p.choose(now, false, true, frameDamage{}, true, false, true) != skipFrame {
			t.Fatal("idle periodic/input made a frame")
		}
		if p.choose(now, false, true, frameDamage{}, false, true, false) != replayFrame {
			t.Fatal("explicit IDR stalled on idle desktop")
		}
		for i := 0; i < 100; i++ {
			if p.choose(now.Add(time.Duration(i)*16*time.Millisecond), true, false, frameDamage{tiny: tinyFixture}, false, false, false) != offerFrame {
				t.Fatal("coalesced before attributable output")
			}
		}
	}
}

func TestPreviewInteractionAndKeyBypass(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		rect                 [4]int32
		input, key, periodic bool
		gap                  time.Duration
	}{
		{"typing-or-wheel", tinyFixture, true, false, false, time.Millisecond},
		{"explicit-IDR", tinyFixture, false, true, false, time.Millisecond},
		{"periodic-with-content", tinyFixture, false, false, true, time.Millisecond},
		{"pointer-scroll-unknown", [4]int32{}, false, false, false, time.Millisecond},
		{"changed-region", [4]int32{0, 0, 3, 3}, false, false, false, time.Millisecond},
		{"sparse-clock", tinyFixture, false, false, false, time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, now := primeStream(t)
			if p.choose(now.Add(tc.gap), true, false, frameDamage{tiny: tc.rect}, tc.input, tc.key, tc.periodic) != offerFrame {
				t.Fatal("first interactive frame missed")
			}
		})
	}
	p, now := primeStream(t)
	if p.choose(now, false, true, frameDamage{}, true, false, false) != replayFrame {
		t.Fatal("input failed to wake a pending tail")
	}
	for i := 1; i <= 12; i++ {
		if p.choose(now.Add(time.Duration(i)*16*time.Millisecond), true, false, frameDamage{tiny: tinyFixture}, false, false, false) != offerFrame {
			t.Fatal("lost the input protection window")
		}
	}
}

func TestPreviewTailBoundAndReset(t *testing.T) {
	p, at := primeStream(t)
	last := p.latest
	p.written(last - 1)
	if !p.pending {
		t.Fatal("late output erased the pending tail")
	}
	for i := 1; i <= maxTailRetries; i++ {
		if p.choose(at.Add(time.Duration(i)*stillPoll), false, true, frameDamage{}, false, false, false) != replayFrame || p.latest != last {
			t.Fatal("retry changed capture tag")
		}
	}
	if got := p.choose(at.Add(time.Second), false, true, frameDamage{}, false, false, false); got != recoverFrame || p.enabled || p.pending {
		t.Fatal("unconfirmed driver kept replaying")
	}
	if p.choose(at, false, true, frameDamage{}, false, false, false) != skipFrame || p.choose(at, true, false, frameDamage{tiny: tinyFixture}, false, false, false) != offerFrame {
		t.Fatal("legacy capture not restored")
	}
	p, at = primeStream(t)
	p.written(p.latest)
	if p.choose(at.Add(time.Hour), false, true, frameDamage{}, false, false, true) != skipFrame {
		t.Fatal("confirmed tail drained more than once")
	}
	old := p.latest
	p.newSource()
	if !p.enabled || p.verified || p.pending || p.choose(at, true, false, frameDamage{tiny: tinyFixture}, false, false, false) != offerFrame || p.latest == old {
		t.Fatal("stale display state")
	}
	for _, bad := range []uint64{old, old - 1, p.latest + 1} {
		trial := p
		if trial.written(bad) || trial.enabled || trial.verified {
			t.Fatalf("capture tag %d outside new source was accepted", bad)
		}
	}
	if p.written(0) || p.enabled || p.pending {
		t.Fatal("unattributed output made pacing trustworthy")
	}
}

func TestPreviewExactRepeats(t *testing.T) {
	var p streamPacing
	p.start(true, false, false)
	start := time.Unix(1, 0)
	p.choose(start, true, false, frameDamage{}, false, true, false)
	p.useNVENC()
	p.written(p.latest)
	same := frameDamage{identical: true}
	at := start
	var reduced int
	for i := 1; i <= 200; i++ {
		at = start.Add(time.Duration(i) * 10 * time.Millisecond)
		prev := p.latest
		switch p.choose(at, true, false, same, false, false, false) {
		case offerFrame:
			if i > 76 && i != 125 && i != 175 {
				t.Fatal("unexpected refresh", i)
			}
			p.written(p.latest)
		case skipFrame:
			if at.Sub(start) < stillArm || p.latest != prev || p.pending || p.captureWaitMS(false) != 200 {
				t.Fatal("duplicate was treated as a pending capture", i)
			}
			reduced++
		default:
			t.Fatal("unexpected replay during repeats")
		}
	}
	if reduced != 123 {
		t.Fatalf("unexpected number of suppressed duplicates: %d", reduced)
	}
	for _, tc := range []struct {
		name                 string
		damage               frameDamage
		input, key, periodic bool
		gap                  time.Duration
	}{
		{"first changed pixel", frameDamage{}, false, false, false, time.Millisecond},
		{"keyboard", same, true, false, false, time.Millisecond},
		{"requested key", same, false, true, false, time.Millisecond},
		{"periodic key", same, false, false, true, time.Millisecond},
		{"sparse repaint", same, false, false, false, stillGap + time.Millisecond},
	} {
		q := p
		if q.choose(at.Add(tc.gap), true, false, tc.damage, tc.input, tc.key, tc.periodic) != offerFrame || !q.pending {
			t.Error(tc.name)
		}
	}
	for _, change := range []func(*streamPacing){
		func(q *streamPacing) { q.newSource() },
		func(q *streamPacing) { q.pending = true },
		func(q *streamPacing) { q.disable() },
		func(q *streamPacing) { q.verified = false },
	} {
		q := p
		change(&q)
		if q.choose(at.Add(time.Millisecond), true, false, same, false, false, false) != offerFrame {
			t.Fatal("coalesced without a confirmed matching previous picture")
		}
	}
	if p.choose(at.Add(time.Second), false, true, frameDamage{}, false, false, true) != skipFrame || p.pending {
		t.Fatal("static timeouts may not generate pictures")
	}
}

func TestPreviewSourceTimeline(t *testing.T) {
	for _, hz := range []int{60, 120, 144, 165, 240} {
		for _, mode := range []string{"patch", "idle", "repaint", "motion", "interactive"} {
			var p streamPacing
			p.start(true, false, false)
			start := time.Unix(1, 0)
			var second int
			for i := 0; i <= hz*2; i++ {
				at := start.Add(time.Duration(i) * time.Second / time.Duration(hz))
				fresh := i == 0 || mode != "idle"
				damage := frameDamage{identical: i > 0 && mode == "repaint"}
				if i > 0 && (mode == "patch" || mode == "interactive") {
					damage.tiny = tinyFixture
				}
				choice := p.choose(at, fresh, !fresh, damage, mode == "interactive", i == 0, false)
				if choice == offerFrame {
					if i > hz {
						second++
					}
					if i == 0 {
						p.useNVENC()
					}
					if !p.written(p.latest) {
						t.Fatal("tag", mode, i)
					}
				} else if choice != skipFrame {
					t.Fatal("unexpected frame", mode, i)
				}
			}
			switch mode {
			case "patch":
				if second < 4 || second > 6 {
					t.Fatalf("%d Hz: %d updates", hz, second)
				}
			case "idle":
				if second != 0 || p.pending {
					t.Fatal("idle")
				}
			case "repaint":
				if second < 1 || second > 3 || p.pending {
					t.Fatal("repeat", hz, second)
				}
			default:
				if second != hz {
					t.Fatalf("%s: %d/%d", mode, second, hz)
				}
			}
			if p.pending {
				if mode != "patch" || p.choose(start.Add(2*time.Second+stillPoll), false, true, frameDamage{}, false, false, false) != replayFrame || !p.written(p.latest) || p.pending {
					t.Fatal("missing final update", hz, mode)
				}
			}
		}
	}
}
