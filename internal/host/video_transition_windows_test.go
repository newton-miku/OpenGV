//go:build ogv_traffic_test

package host

import (
	"fmt"
	"math"
	"os"
	"testing"
	"time"
	"unsafe"

	"opengv/internal/media"
)

// One continuous reference chain per run. Don't reset the encoder or the
// pacer at the very boundaries where a stale picture could otherwise hide.
func TestNVTrafficTransition(t *testing.T) {
	if os.Getenv("OGV_TEST_NV_TRAFFIC") != "1" {
		t.Skip("set OGV_TEST_NV_TRAFFIC=1 for the private-texture NVENC matrix")
	}
	for _, codec := range []string{"h264", "hevc", "av1"} {
		t.Run(codec, func(t *testing.T) {
			run := trafficCase{codec: codec, scene: "transition", uhd: os.Getenv("OGV_TEST_NV_TRAFFIC_4K") == "1", seconds: 6}
			base := measureTraffic(t, run)
			run.paced = true
			paced := measureTraffic(t, run)
			if paced.frames >= base.frames {
				t.Fatalf("no frame reduction: base=%+v paced=%+v", base, paced)
			}
			if base.finalTickBytes == 0 || paced.finalTickBytes == 0 || base.lastSecond < base.finalTickBytes || paced.lastSecond < paced.finalTickBytes {
				t.Fatalf("final update not charged: base=%+v paced=%+v", base, paced)
			}
			// Compare identical source windows. Rate control can spend saved
			// bits on later pictures; byte counts are observations, not gates.
			t.Logf("NV_TRANSITION codec=%s uhd=%t base_after_idr_B=%d paced_after_idr_B=%d base_last_B=%d paced_tail_B=%d",
				codec, run.uhd, base.sent, paced.sent, base.finalTickBytes, paced.finalTickBytes)
		})
	}
}

type trafficTransition struct {
	run           trafficCase
	fps           int
	full          media.FrameActivity
	before, after int
	refs          []transitionSample
}

// [0,1] repeat, (1,2] pan, (2,3.5] blink with a single pulse at 3s,
// (3.5,5] repeat the *last* patch, (5,6] blink then stop drawing.
// Only creation uses index zero; only the last patch uses 4*fps.
func (m *trafficTransition) step(t *testing.T, s *session, i int, at, lastKey time.Time, submit func(int, bool)) {
	t.Helper()
	p, fps, paced := &s.pacing, m.fps, m.run.paced
	pulse, stop := 3*fps, 7*fps/2
	scene, index, a := 0, i, m.full
	switch {
	case i > fps && i <= 2*fps:
		scene, index = 2, i-fps
	case (i > 2*fps && i <= stop) || i > 5*fps:
		scene, index = 1, i-2*fps
		x, y := int32(a.Width/2), int32(a.Height/2)
		a.Bounds = [4]int32{x - 32, y - 12, x + 32, y + 12}
	}
	same, ok := media.TestRepaint(m.run.uhd, scene, index, paced)
	if !ok || same != (paced && scene == 0 && i != 0) {
		t.Fatalf("tick %d scene=%d index=%d: ok=%t identical=%t", i, scene, index, ok, same)
	}
	a.Identical = same
	d := s.pacingDamage(a)
	if i == pulse {
		s.videoInput.Store(true)
	}
	input := s.videoInteraction(d)
	if input != (i == pulse) || s.videoInput.Load() {
		t.Fatalf("tick %d: input pulse lost or repeated", i)
	}
	periodic := s.periodicKeyDue(at, lastKey, d, input)
	// Prove these wakeups aren't scheduled refreshes. For the no-input
	// control keep the same patch damage, otherwise continue repeating.
	wake := i == fps+1 || i == 5*fps+1 || input
	if paced && wake {
		quiet, damage := *p, frameDamage{identical: true}
		if input {
			damage = d
		}
		if quiet.choose(at, true, false, damage, false, false, periodic) != skipFrame {
			t.Fatalf("tick %d: control was not throttled", i)
		}
	}
	prev := p.latest
	choice := p.choose(at, true, false, d, input, i == 0, periodic)
	if choice == skipFrame && same {
		if p.pending || p.latest != prev {
			t.Fatalf("tick %d: repeat invented a pending capture", i)
		}
		if i <= fps {
			m.before++
		} else {
			m.after++
		}
		return
	}
	if paced && (!p.pending || p.latest == prev) {
		t.Fatalf("tick %d: missing fresh capture tag", i)
	}
	switch choice {
	case offerFrame:
		submit(i, i == 0 || periodic)
	case skipFrame:
		// No pan (including its first frame) or input feedback may be lost.
		if !paced || scene != 1 || wake || index == 1 || (i >= pulse && i <= stop) {
			t.Fatalf("tick %d: dropped scene=%d index=%d input=%t", i, scene, index, input)
		}
	default:
		t.Fatalf("tick %d: unexpected choice %d on fresh capture", i, choice)
	}
	// Leave the pending dark patch for measureTraffic's normal timeout,
	// same-tag receipt check and last-second accounting.
	if i == m.run.seconds*fps && paced && (m.before == 0 || m.after == 0 || !p.pending) {
		t.Fatalf("missing coverage: before=%d after=%d pending=%t", m.before, m.after, p.pending)
	}
}

const transitionW, transitionH = 128, 64

type transitionSample struct {
	tick int
	y    []byte
}

// Extract native Y, not a range-expanded RGB/gray conversion.
func transitionCrop() (string, int) {
	return fmt.Sprintf("crop=%d:%d,extractplanes=y", transitionW, transitionH), transitionW * transitionH
}

// Copy just the centered crop before the next capture invalidates the borrow.
func (m *trafficTransition) record(i int, frame media.Frame) {
	w, h := m.full.Width, m.full.Height
	src := unsafe.Slice((*byte)(frame.P), w*h)
	dst := make([]byte, 0, transitionW*transitionH)
	for row := range transitionH {
		x := ((h-transitionH)/2+row)*w + (w-transitionW)/2
		dst = append(dst, src[x:x+transitionW]...)
	}
	m.refs = append(m.refs, transitionSample{i, dst})
}

func (m *trafficTransition) checkPixels(t *testing.T, pixels []byte) {
	t.Helper()
	run, fps, refs := m.run, m.fps, m.refs
	if len(refs) < 2 || len(pixels) != len(refs)*transitionW*transitionH || refs[0].tick != 0 || refs[len(refs)-1].tick != run.seconds*fps {
		t.Fatalf("incomplete transition: %d references, %d decoded bytes", len(refs), len(pixels))
	}
	mae := func(a, b []byte) float64 {
		var sum float64
		for i, v := range a {
			sum += math.Abs(float64(v) - float64(b[i]))
		}
		return sum / float64(len(a))
	}
	var prev []byte
	var still, first, worst, stopped, settled, pulse, penultimate, final float64
	for j, ref := range refs {
		got := pixels[:len(ref.y)]
		pixels = pixels[len(ref.y):]
		err := mae(got, ref.y)
		switch {
		case ref.tick <= fps:
			still = err
		case ref.tick <= 2*fps:
			// Every pan must match the current source better than the
			// previous source, and beat holding the last decoded picture.
			stale, held := mae(got, refs[j-1].y), mae(prev, ref.y)
			if err >= stale || err >= held {
				t.Fatalf("motion tick %d: current MAE %.2f, stale %.2f, held %.2f", ref.tick, err, stale, held)
			}
			if ref.tick == fps+1 {
				first = err
			}
			worst = max(worst, err)
		default:
			// Classify the interior by the nearest fixture luma. Don't
			// require bit-exact reconstruction or a codec-specific PSNR.
			var sum int
			for row := transitionH/2 - 8; row < transitionH/2+8; row++ {
				x := row*transitionW + transitionW/2
				for _, v := range got[x-16 : x+16] {
					sum += int(v)
				}
			}
			penultimate, final = final, float64(sum)/(32*16)
			level := byte(140)
			if final < (32+140)/2 {
				level = 32
			} else if final > (140+220)/2 {
				level = 220
			}
			want := ref.y[transitionH/2*transitionW+transitionW/2]
			if level != want || (level == 32) != (ref.tick == run.seconds*fps) {
				t.Fatalf("patch tick %d: decoded Y=%.2f, source=%d", ref.tick, final, want)
			}
			// Same source pixels at the end of input feedback and after
			// refinement, so a positive MAE delta is a measurable regression.
			switch {
			case ref.tick == 3*fps:
				pulse = final
			case ref.tick == 7*fps/2:
				stopped, settled = err, err
			case ref.tick > 7*fps/2 && ref.tick <= 5*fps:
				settled = err
			}
		}
		prev = got
	}
	t.Logf("NV_TRANSITION_Y codec=%s fps=%d paced=%t still_mae=%.2f first_motion_mae=%.2f worst_motion_mae=%.2f pulse_y=%.2f stopped_mae=%.2f settled_mae=%.2f delta_mae=%+.2f previous_y=%.2f final_y=%.2f",
		run.codec, fps, run.paced, still, first, worst, pulse, stopped, settled, settled-stopped, penultimate, final)
}
