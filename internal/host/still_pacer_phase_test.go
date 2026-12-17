package host

import (
	"testing"
	"time"
)

// Frame zero is A. At 40 Hz alternating 8 and 7 changes advances by 15
// every pair, showing only B and C after the warmup.
func TestStillPacer40HzABC(t *testing.T) {
	const hz = 40
	start := time.Unix(1, 0)
	area := [4]int32{20, 32, 29, 48}
	var p stillPacer
	var phases [3]int
	var strides []int
	last := 0
	for i := 0; i < 14*hz; i++ {
		if !p.encode(start.Add(time.Duration(i)*time.Second/hz), area, false) {
			continue
		}
		p.sent(p.latest)
		if i >= 2*hz {
			phases[i%3]++
			if len(strides) < 12 {
				strides = append(strides, i-last)
			}
		}
		last = i
	}
	t.Logf("40 Hz steady 12s A/B/C: %v, first strides: %v", phases, strides)
	if min(phases[0], phases[1], phases[2]) < 16 {
		t.Fatal("starved animation phase")
	}
}

// Check every steady four-second window under both frame timestamp rounding
// and a fixed, integer-nanosecond capture step.
// 26 Hz is the first integer rate with six acquisitions per 200 ms offer.
func TestStillPacerDenseShortCycles(t *testing.T) {
	t.Run("source-clock", func(t *testing.T) { checkStillPacerCycles(t, false) })
	t.Run("fixed-step", func(t *testing.T) { checkStillPacerCycles(t, true) })
}

func checkStillPacerCycles(t *testing.T, fixedStep bool) {
	start := time.Unix(1, 0)
	area := [4]int32{20, 32, 29, 48}
	for hz := 26; hz <= 240; hz++ {
		step := time.Second / time.Duration(hz)
		elapsed := func(i int) time.Duration {
			if fixedStep {
				return time.Duration(i) * step
			}
			return time.Duration(i) * time.Second / time.Duration(hz)
		}
		maxAdvance := min(step+time.Nanosecond, 34*time.Millisecond)
		var p stillPacer
		var last time.Time
		var early bool
		var counts [6][5]int
		count := func(i, delta int) {
			for period := 2; period <= 5; period++ {
				counts[period][i%period] += delta
			}
		}
		var window []int
		for i := 0; i <= 12*hz; i++ {
			at := start.Add(elapsed(i))
			age := at.Sub(last)
			if p.encode(at, area, false) {
				p.sent(p.latest)
				if i > 2*hz && (age < stillTick-maxAdvance || early && age < stillTick) {
					t.Fatalf("%d Hz frame %d: too early after %v, previous early=%t", hz, i, age, early)
				}
				last, early = at, age < stillTick
				window = append(window, i)
				count(i, 1)
			} else if at.Sub(start) < stillArm || age >= stillTick {
				t.Fatalf("%d Hz frame %d: skipped a due offer", hz, i)
			}
			for len(window) > 0 && elapsed(i)-elapsed(window[0]) >= 4*time.Second {
				count(window[0], -1)
				window = window[1:]
			}
			if i < 6*hz {
				continue
			}
			if len(window) < 16 || len(window) > 22 {
				t.Fatalf("%d Hz frame %d: %d offers in 4s", hz, i, len(window))
			}
			for period := 2; period <= 5; period++ {
				for phase, n := range counts[period][:period] {
					if n == 0 || period == 2 && n < 4 {
						t.Fatalf("%d Hz frame %d: phase %d/%d seen %d times in %v", hz, i, phase, period, n, window)
					}
				}
			}
		}
	}
}

// Insert an exact repaint just before a change that would otherwise be
// advanced. It interrupts dense motion without moving the regular deadline.
func TestStillPacerRepaintBreaksStride(t *testing.T) {
	const step = time.Second / 40
	area := [4]int32{20, 32, 29, 48}
	start := time.Unix(1, 0)
	var p stillPacer
	for i := 0; i < 80; i++ {
		at := start.Add(time.Duration(i) * step)
		before := p
		if !p.encode(at, area, false) {
			continue
		}
		p.sent(p.latest)
		if at.Sub(start) < stillArm || at.Sub(before.lastOffer) >= stillTick {
			continue
		}
		if before.repaint(at.Add(-step/2), area, false) || before.encode(at, area, false) {
			t.Fatal("extrapolated across an exact repaint")
		}
		if !before.flush(at, true) || !before.flush(at.Add(stillPoll), false) {
			t.Fatal("lost wake or tail after an interrupted stride")
		}
		if !before.encode(at.Add(step), area, false) {
			t.Fatal("missed regular deadline after repaint")
		}
		return
	}
	t.Fatal("no early offer to interrupt")
}

// Use the patch traffic fixture's first key, four-second clock and final
// change. Only the selection and tail are exercised here.
func TestStillPacerPatchTimeline(t *testing.T) {
	start := time.Unix(1, 0)
	area := [4]int32{320, 180, 384, 204}
	for _, hz := range []int{60, 144} {
		var p stillPacer
		var phases [2]int
		var frames, last int
		for i := 0; i <= 4*hz; i++ {
			at := start.Add(time.Duration(i) * time.Second / time.Duration(hz))
			if !p.encode(at, area, i == 0) {
				continue
			}
			p.sent(p.latest)
			if i > 0 {
				frames++
			}
			if i > 3*hz/4 && i < 4*hz {
				want := 29
				if hz == 60 {
					want = 12 - (phases[0]+phases[1])%2
				}
				if i-last != want {
					t.Fatalf("%d Hz tick %d: stride %d, want %d", hz, i, i-last, want)
				}
				phases[i%2]++
			}
			last = i
		}
		if !p.flush(start.Add(4*time.Second+stillPoll), false) || min(phases[0], phases[1]) < 4 {
			t.Fatalf("%d Hz: missing tail or brightness, phases=%v", hz, phases)
		}
		t.Logf("%d Hz: %d offers excluding key, 1 tail, active brightness phases %v", hz, frames, phases)
	}
}
