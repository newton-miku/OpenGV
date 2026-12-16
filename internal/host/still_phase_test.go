package host

import (
	"testing"
	"time"
)

// A small animated indicator can alternate every acquisition. Sampling
// exactly every 200 ms at 60 Hz sees only one state forever. Verify the
// current source ordinal, not just that we sent a reasonable frame count.
func TestStillDenseAnimationPhases(t *testing.T) {
	for _, hz := range []int{30, 50, 60, 90, 100, 120, 144, 165, 240} {
		p, start, changed, _ := tinyOverlapStream(t)
		var phases [2]int
		var last time.Time
		for i := 1; i <= 6*hz; i++ {
			at := start.Add(time.Duration(i) * time.Second / time.Duration(hz))
			prior := p
			choice := p.choose(at, true, false, changed, false, false, false)
			if choice == offerFrame {
				if !p.written(p.latest) {
					t.Fatal("missing receipt")
				}
				if i > 2*hz {
					phases[i&1]++
					// No latency trade: a selection may move forward by
					// one acquisition, never delay an already due frame.
					if !last.IsZero() {
						gap := at.Sub(last)
						tick := time.Second/time.Duration(hz) + 1
						if gap < stillTick-tick || gap > stillTick+tick {
							t.Fatalf("%d Hz: sampling gap %v", hz, gap)
						}
					}
					last = at
				}
			} else if choice != skipFrame || !p.pending || !p.flush(at.Add(stillPoll), false) {
				t.Fatal("lost tail budget", hz, i)
			}
			for _, input := range []bool{true, false} {
				now := prior
				if now.choose(at, true, false, changed, input, !input, false) != offerFrame {
					t.Fatal("skipped input or key", hz, i)
				}
			}
		}
		n := phases[0] + phases[1]
		t.Logf("%d Hz steady 4s phases: %v", hz, phases)
		if min(phases[0], phases[1]) < 4 || n < 16 || n > 22 {
			t.Errorf("%d Hz phase lock or budget regression: %v", hz, phases)
		}
	}
}
