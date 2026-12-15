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
		if p.choose(now, true, false, tinyFixture, false, false, false) == skipFrame {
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
	if p.choose(at, true, false, tinyFixture, false, true, false) != offerFrame || !p.useLegacyMFT(false) || p.enabled || p.pending {
		t.Fatal("software MFT did not revert on its first submission")
	}
	for i := 0; i < 160; i++ {
		at = at.Add(16 * time.Millisecond)
		if p.choose(at, true, false, tinyFixture, false, false, false) != offerFrame {
			t.Fatal("software stream was coalesced")
		}
	}
	if p.choose(at.Add(time.Second), false, true, tinyFixture, false, false, true) != skipFrame {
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
	if p.enabled || p.choose(at, true, false, tinyFixture, true, false, false) != offerFrame || !p.pending {
		t.Fatal("default stream must track, not coalesce, the first capture")
	}
	soft, nv, unknown := p, p, p
	nv.useNVENC(true)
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
		if p.choose(at, false, true, [4]int32{}, false, false, false) != replayFrame {
			t.Fatal("empty output lost the tail")
		}
	}
	if p.choose(at.Add(stillPoll), false, true, [4]int32{}, false, false, false) != recoverFrame || p.tracking() || p.pending {
		t.Fatal("unconfirmed default tail did not return to legacy cadence")
	}
	p.start(true, false, false)
	p.useNVENC(true)
	if !p.enabled {
		t.Fatal("opt-in AVC NVENC lost coalescing")
	}
	p.useNVENC(false)
	if p.tracking() {
		t.Fatal("non-AVC NVENC cannot attribute output")
	}
}

func TestPreviewRecoveryWaitIsBounded(t *testing.T) {
	var p streamPacing
	p.start(false, false, false)
	at := time.Unix(1, 0)
	if p.captureWaitMS(true) != 200 {
		t.Fatal("polled before the first capture")
	}
	p.choose(at, true, false, tinyFixture, false, false, false)
	p.written(p.latest)
	if p.captureWaitMS(false) != 200 || p.captureWaitMS(true) != 32 {
		t.Fatal("only a known key request should shorten the idle wait")
	}
	for range maxTailRetries {
		at = at.Add(stillPoll)
		if p.choose(at, false, true, [4]int32{}, false, true, false) != replayFrame || p.pending {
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
		p.choose(at, true, false, tinyFixture, false, false, false)
		old := p.latest
		p.written(old)
		p.newSource()
		at = at.Add(stillPoll)
		if p.choose(at, false, true, [4]int32{}, false, true, false) != replayFrame || p.pending || p.latest != old {
			t.Fatal("an IDR request alone cannot prove a cache hit")
		}
		p.cached(at)
		id := p.latest
		if id == 0 || id == old || !p.pending || p.verified {
			t.Fatal("cached picture reused the old encoder's tag or receipt")
		}
		at = at.Add(stillPoll)
		if p.choose(at, false, true, [4]int32{}, false, true, false) != replayFrame {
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
		if p.choose(now, false, true, [4]int32{}, true, false, true) != skipFrame {
			t.Fatal("idle periodic/input made a frame")
		}
		if p.choose(now, false, true, [4]int32{}, false, true, false) != replayFrame {
			t.Fatal("explicit IDR stalled on idle desktop")
		}
		for i := 0; i < 100; i++ {
			if p.choose(now.Add(time.Duration(i)*16*time.Millisecond), true, false, tinyFixture, false, false, false) != offerFrame {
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
			if p.choose(now.Add(tc.gap), true, false, tc.rect, tc.input, tc.key, tc.periodic) != offerFrame {
				t.Fatal("first interactive frame missed")
			}
		})
	}
	p, now := primeStream(t)
	if p.choose(now, false, true, [4]int32{}, true, false, false) != replayFrame {
		t.Fatal("input failed to wake a pending tail")
	}
	for i := 1; i <= 12; i++ {
		if p.choose(now.Add(time.Duration(i)*16*time.Millisecond), true, false, tinyFixture, false, false, false) != offerFrame {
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
		if p.choose(at.Add(time.Duration(i)*stillPoll), false, true, [4]int32{}, false, false, false) != replayFrame || p.latest != last {
			t.Fatal("retry changed capture tag")
		}
	}
	if got := p.choose(at.Add(time.Second), false, true, [4]int32{}, false, false, false); got != recoverFrame || p.enabled || p.pending {
		t.Fatal("unconfirmed driver kept replaying")
	}
	if p.choose(at, false, true, [4]int32{}, false, false, false) != skipFrame || p.choose(at, true, false, tinyFixture, false, false, false) != offerFrame {
		t.Fatal("legacy capture not restored")
	}
	p, at = primeStream(t)
	p.written(p.latest)
	if p.choose(at.Add(time.Hour), false, true, [4]int32{}, false, false, true) != skipFrame {
		t.Fatal("confirmed tail drained more than once")
	}
	old := p.latest
	p.newSource()
	if !p.enabled || p.verified || p.pending || p.choose(at, true, false, tinyFixture, false, false, false) != offerFrame || p.latest == old {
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
