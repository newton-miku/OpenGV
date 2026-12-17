package host

import (
	"testing"
	"time"
)

// Drive just the sender state machine. An empty encoder result never calls
// written, and recoverFrame falls through to borrowing the same cache.
func exhaustMFTTail(t *testing.T, preferred bool) (streamPacing, time.Time) {
	t.Helper()
	var p streamPacing
	p.start(preferred, false, false)
	at := time.Unix(1, 0)
	if p.choose(at, true, false, frameDamage{}, false, true, false) != offerFrame ||
		p.useLegacyMFT(true) || !p.written(p.latest) {
		t.Fatal("missing initial hardware receipt")
	}
	at = at.Add(stillPoll)
	if p.choose(at, true, false, frameDamage{}, false, false, false) != offerFrame || !p.pending {
		t.Fatal("missing update A")
	}
	a := p.latest
	for i := 0; i < maxTailRetries; i++ {
		at = at.Add(stillPoll)
		if p.choose(at, false, true, frameDamage{}, false, false, false) != replayFrame {
			t.Fatalf("lost retry %d", i+1)
		}
		p.cached(at)
		if preferred {
			at = at.Add(time.Millisecond)
			if p.choose(at, true, false, frameDamage{identical: true}, false, false, false) != offerFrame {
				t.Fatal("stalled MFT must keep receiving the current picture")
			}
		}
		if p.latest != a || p.retries != i+1 {
			t.Fatal("cache or exact repaint renewed the retry budget")
		}
	}
	at = at.Add(stillPoll)
	if p.choose(at, false, true, frameDamage{}, false, false, false) != recoverFrame ||
		p.tracking() || p.pending || p.captureWaitMS(false) != 200 {
		t.Fatal("exhaustion must stop polling and request a clean key")
	}
	p.cached(at)
	return p, at
}

// After a successful initial IDR the worker can send attributable P pictures
// while a peer refresh stays latched. Only a written IDR clears that request.
func TestMFTTailOrdinaryRefresh(t *testing.T) {
	for _, preferred := range []bool{false, true} {
		var p streamPacing
		p.start(preferred, false, false)
		at := time.Unix(1, 0)
		if p.choose(at, true, false, frameDamage{}, false, true, false) != offerFrame || p.useLegacyMFT(true) {
			t.Fatal("missing initial hardware submission")
		}
		tag := p.latest
		p.keyWritten()
		if !p.written(tag) || p.pending || p.lostReceipt {
			t.Fatal("initial IDR did not settle")
		}

		var requests keyframeRequests
		requested := false
		timeout := func(wantWait int, want frameChoice) {
			t.Helper()
			// The worker checks for requests before capture, but only consumes
			// them after capture. A new round can start on a 200 ms wait.
			wait := p.captureWaitMS(requested || requests.Load())
			at = at.Add(time.Duration(wait) * time.Millisecond)
			requested = requests.take(&p) || requested
			got := p.choose(at, false, true, frameDamage{}, false, requested, false)
			if wait != wantWait || got != want {
				t.Fatalf("preferred=%t wait=%dms choice=%d, want %dms/%d; pending=%t lostReceipt=%t retries=%d keyRetries=%d",
					preferred, wait, got, wantWait, want, p.pending, p.lostReceipt, p.retries, p.keyRetries)
			}
			if got == replayFrame {
				p.cached(at)
			}
		}

		for round := 0; round < 2; round++ {
			requests.fromPeer()
			for i := 0; i < maxTailRetries; i++ {
				if round > 0 && i == 1 {
					requests.fromPeer() // duplicate during an active round
				}
				wait := 32
				if round > 0 && i == 0 {
					wait = 200
				}
				timeout(wait, replayFrame)
				if !p.written(tag) || p.latest != tag || p.pending || p.lostReceipt {
					t.Fatal("cached P picture changed the confirmed tail")
				}
			}
			if round > 0 {
				requests.fromTransport() // backpressure cannot renew the round
			}
			for range 2 * maxTailRetries {
				timeout(200, skipFrame)
			}
			if p.retries != 0 || !p.tracking() || !p.verified {
				t.Fatal("idle refresh consumed tail retries or discarded attribution")
			}
		}

		// A late P picture must not settle a new capture. Its own tail
		// still gets every retry, without renewing the stuck IDR request.
		at = at.Add(time.Second)
		if p.choose(at, true, false, frameDamage{}, false, requested, false) != offerFrame ||
			p.latest == tag || !p.pending || p.enabled != preferred {
			t.Fatal("exhausted idle refresh blocked a new capture")
		}
		next := p.latest
		for range maxTailRetries {
			if !p.written(tag) || !p.pending {
				t.Fatal("late P picture retired the new tail")
			}
			timeout(32, replayFrame)
		}
		if p.latest != next || !p.written(next) || p.pending || p.lostReceipt {
			t.Fatal("the new tail did not settle on its final attempt")
		}
		timeout(200, skipFrame)
	}
}

func TestMFTTailNextIsolatedChange(t *testing.T) {
	for _, preferred := range []bool{false, true} {
		p, at := exhaustMFTTail(t, preferred)
		a := p.latest
		// A's recovery IDR can arrive either immediately or on B's call.
		for _, lateKey := range []bool{false, true} {
			q := p
			if !lateKey {
				q.keyWritten()
				q.written(0)
			}
			wake := at.Add(time.Second)
			if q.choose(wake, true, false, frameDamage{}, false, lateKey, false) != offerFrame ||
				!q.tracking() || !q.pending || q.enabled || q.latest == a || q.latest == 0 {
				t.Fatalf("preferred=%t lateKey=%t: B has no independent tail", preferred, lateKey)
			}
			b := q.latest
			if lateKey {
				q.keyWritten()
			}
			if !q.written(a) || !q.pending || q.verified || q.captureWaitMS(false) != 32 {
				t.Fatal("A's delayed output credited B or repeated the recovery request")
			}
			wake = wake.Add(stillPoll)
			if q.choose(wake, false, true, frameDamage{}, false, false, false) != replayFrame {
				t.Fatal("B needs a cache submission on a quiet desktop")
			}
			q.cached(wake)
			if q.latest != b || !q.written(b) || q.pending || q.enabled || q.captureWaitMS(false) != 200 ||
				q.choose(wake.Add(time.Second), false, true, frameDamage{}, false, false, false) != skipFrame {
				t.Fatal("matching B failed to settle, or coalescing was re-enabled")
			}
		}
	}
}

func TestMFTTailRecoveryIsBounded(t *testing.T) {
	p, at := exhaustMFTTail(t, true)
	a := p.latest
	// The host latches requestedIDR until a real key is written. Leave
	// room for a delayed key, but even a silent MFT must eventually idle.
	replays := 0
	for i := 0; i < 4*maxTailRetries; i++ {
		at = at.Add(200 * time.Millisecond)
		if p.captureWaitMS(true) != 200 {
			t.Fatal("exhausted picture resumed fast polling")
		}
		switch p.choose(at, false, true, frameDamage{}, false, true, false) {
		case replayFrame:
			p.cached(at)
			replays++
		case skipFrame:
		default:
			t.Fatal("re-entered recovery without a capture")
		}
		if p.tracking() || p.pending || p.latest != a {
			t.Fatal("idle recovery revived A")
		}
	}
	if replays == 0 || replays > maxTailRetries {
		t.Fatalf("latched IDR triggered %d slow retries", replays)
	}

	// New pixels still get a tail even if the forced key never came.
	// A matching P picture can settle B without satisfying needKey.
	at = at.Add(time.Second)
	if p.choose(at, true, false, frameDamage{}, false, true, false) != offerFrame ||
		!p.pending || p.latest == a || !p.written(0) || !p.pending || p.verified {
		t.Fatal("untagged recovery output retired B or retriggered the key")
	}
	at = at.Add(stillPoll)
	if p.choose(at, false, true, frameDamage{}, false, true, false) != replayFrame {
		t.Fatal("stalled IDR blocked B")
	}
	p.cached(at)
	if !p.written(p.latest) || p.pending {
		t.Fatal("B did not settle")
	}
	for i := 0; i < 2*maxTailRetries; i++ {
		at = at.Add(200 * time.Millisecond)
		choice := p.choose(at, false, true, frameDamage{}, false, true, false)
		if choice == replayFrame {
			p.cached(at)
			p.written(p.latest)
		}
		if i >= maxTailRetries && choice != skipFrame {
			t.Fatal("non-key output kept the same IDR request alive forever")
		}
	}
	if p.captureWaitMS(true) != 200 {
		t.Fatal("a stalled key left the encoder polling at the tail cadence")
	}
	at = at.Add(time.Second)
	p.choose(at, false, true, frameDamage{}, false, false, false)
	if p.choose(at.Add(time.Second), false, true, frameDamage{}, false, true, false) != replayFrame {
		t.Fatal("blocked a later independent IDR request")
	}
}

func TestMFTTailPeerRequestAfterExhaustion(t *testing.T) {
	p, at := exhaustMFTTail(t, false)
	var requests keyframeRequests
	for round := 0; round < 3; round++ {
		for i := 0; i < maxTailRetries; i++ {
			at = at.Add(200 * time.Millisecond)
			if i == 1 {
				requests.fromPeer()
				if !requests.take(&p) || p.keyRetries != 1 {
					t.Fatal("duplicate peer request renewed an active drain")
				}
			}
			if p.choose(at, false, true, frameDamage{}, false, true, false) != replayFrame {
				t.Fatalf("round %d: missing attempt %d", round, i+1)
			}
			p.cached(at)
		}
		at = at.Add(200 * time.Millisecond)
		requests.fromTransport()
		if !requests.take(&p) || p.choose(at, false, true, frameDamage{}, false, true, false) != skipFrame {
			t.Fatal("failed write restarted its own exhausted budget")
		}
		requests.fromTransport()
		requests.fromPeer()
		requests.fromTransport()
		if !requests.Load() || !requests.take(&p) || requests.Load() || p.keyRetries != 0 || p.tracking() {
			t.Fatal("missed a new peer refresh colliding with backpressure")
		}
	}
}

func TestMFTTailRepeatedExhaustion(t *testing.T) {
	p, at := exhaustMFTTail(t, true)
	for round := 0; round < 2; round++ {
		old := p.latest
		p.keyWritten()
		at = at.Add(time.Second)
		if p.choose(at, true, false, frameDamage{identical: true}, false, false, false) != offerFrame ||
			p.pending || p.tracking() || p.latest != old {
			t.Fatal("an exact redraw restarted the exhausted tail")
		}
		at = at.Add(stillPoll)
		p.choose(at, true, false, frameDamage{}, false, false, false)
		if !p.pending || p.latest == old || p.enabled || p.retries != 0 {
			t.Fatal("missing fresh tail after recovery", round)
		}
		tag := p.latest
		for i := 0; i < maxTailRetries; i++ {
			at = at.Add(stillPoll)
			if p.choose(at, false, true, frameDamage{}, false, false, false) != replayFrame {
				t.Fatal("retry stopped prematurely", round, i)
			}
			p.cached(at)
			at = at.Add(time.Millisecond)
			if p.choose(at, true, false, frameDamage{identical: true}, false, false, false) != offerFrame ||
				p.latest != tag || p.retries != i+1 {
				t.Fatal("a redraw renewed the resumed tail")
			}
			p.keyWritten() // an old key is still an old picture
			if !p.written(old) || !p.written(0) || p.verified || !p.pending || p.latest != tag || p.retries != i+1 {
				t.Fatal("unrelated receipt modified the outstanding tail")
			}
		}
		at = at.Add(stillPoll)
		if p.choose(at, false, true, frameDamage{}, false, false, false) != recoverFrame || p.tracking() {
			t.Fatal("failed to bound the next stalled capture", round)
		}
	}
}

func TestMFTTailDelayedKeyAcrossChanges(t *testing.T) {
	p, at := exhaustMFTTail(t, false)
	at = at.Add(time.Second)
	p.choose(at, true, false, frameDamage{}, false, true, false)
	b := p.latest
	at = at.Add(stillPoll)
	p.choose(at, true, false, frameDamage{}, false, true, false)
	c := p.latest
	p.keyWritten()
	if b == c || !p.written(b) || !p.pending || p.enabled {
		t.Fatal("a valid but delayed key settled the next change")
	}
	at = at.Add(stillPoll)
	if p.choose(at, false, true, frameDamage{}, false, false, false) != replayFrame {
		t.Fatal("no cache submission for C after B's key")
	}
	p.cached(at)
	if p.latest != c || !p.written(c) || p.pending {
		t.Fatal("C did not settle on its own receipt")
	}
}

func TestMFTTailRecoveryScope(t *testing.T) {
	base, at := exhaustMFTTail(t, true)
	for _, tc := range []struct {
		name string
		stop func(*streamPacing)
	}{
		{"NVENC", func(p *streamPacing) { p.useNVENC() }},
		{"software", func(p *streamPacing) { p.useLegacyMFT(false) }},
		{"new source", func(p *streamPacing) { p.newSource() }},
		{"watch", func(p *streamPacing) { p.start(true, true, false) }},
		{"web", func(p *streamPacing) { p.start(true, false, true) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := base
			tc.stop(&p)
			if p.choose(at.Add(time.Second), true, false, frameDamage{}, false, false, false) != offerFrame ||
				p.tracking() || p.pending || p.choose(at.Add(2*time.Second), false, true, frameDamage{}, false, false, false) != skipFrame {
				t.Fatal("paused MFT tracking crossed a backend or admission boundary")
			}
		})
	}
}
