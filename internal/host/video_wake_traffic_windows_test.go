//go:build ogv_traffic_test

package host

import (
	"fmt"
	"math"
	"os"
	"testing"
	"time"

	"opengv/internal/media"
)

// Refine one stationary frame, stop drawing, then change a single patch
// and stop again. The absence of later frames is part of the assertion.
func TestNVTrafficWake(t *testing.T) {
	if os.Getenv("OGV_TEST_NV_TRAFFIC") != "1" {
		t.Skip("requires the private-texture NVENC fixture")
	}
	for _, codec := range []string{"h264", "hevc", "av1"} {
		for _, at := range []int{9, 10, 12, 30, 45} {
			t.Run(fmt.Sprintf("%s/%ds", codec, at), func(t *testing.T) {
				run := trafficCase{scene: "wake", codec: codec, uhd: os.Getenv("OGV_TEST_NV_TRAFFIC_4K") == "1", seconds: at, paced: true}
				current := measureTraffic(t, run)
				if current.refreshes != 0 || current.lastFrames != 1 || current.finalTickBytes == 0 {
					t.Fatalf("unexpected periodic refresh or missing wake: %+v", current)
				}
				if at == 12 {
					run.legacy = true
					control := measureTraffic(t, run)
					if control.refreshes != 1 || control.lastFrames != 1 || control.finalTickBytes == 0 || current.frames != control.frames {
						t.Fatalf("control did not exercise isolated IDR: %+v", control)
					}
					t.Logf("NV_WAKE_BYTES codec=%s uhd=%t legacy=%d patched=%d", codec, run.uhd, control.finalTickBytes, current.finalTickBytes)
				}
				// At 10s the pointer is one tick before the deadline and
				// the desktop lands on it. At 12s both are already past it.
				if at == 10 || at == 12 {
					run.legacy, run.pointer = false, true
					click := measureTraffic(t, run)
					if click.refreshes != 0 || click.lastFrames != 2 || click.finalTickBytes == 0 || click.frames != current.frames+1 {
						t.Fatalf("pointer wake consumed the click exception: %+v", click)
					}
				}
			})
		}
	}
}

func (m *trafficTransition) wake(t *testing.T, s *session, i int, now, lastKey time.Time, submit func(int, bool)) {
	t.Helper()
	final := i == m.fps*m.run.seconds
	pointer := m.run.pointer && i+1 == m.fps*m.run.seconds
	if i > m.fps && !final && !pointer {
		// DXGI timed out. Even when the timer expires this is not new content.
		if i%(m.fps/5) == 0 && s.pacing.choose(now, false, true, frameDamage{}, false, false, s.periodicKeyDue(now, lastKey, frameDamage{}, false)) != skipFrame {
			t.Fatalf("extra idle output before wake at %d", i)
		}
		return
	}
	a := m.full
	scene, index := 0, i
	if pointer {
		a.Pointer, a.NewContent, a.LocalInput = true, false, true
		a.Bounds = [4]int32{}
		s.videoInput.Store(true)
	}
	if final {
		scene, index = 1, 1 // 64x24 bright centre patch, unchanged surroundings
		x, y := int32(a.Width/2), int32(a.Height/2)
		a.Bounds = [4]int32{x - 32, y - 12, x + 32, y + 12}
		a.LocalInput = true // no TinyRect or exact-repaint shortcut
		s.videoInput.Store(true)
	}
	same, ok := media.TestRepaint(m.run.uhd, scene, index, !a.LocalInput)
	if !ok || same != (i > 0 && !final && !pointer) {
		t.Fatalf("wrong texture evidence at %d: ok=%v same=%v", i, ok, same)
	}
	a.Identical = same
	damage := s.pacingDamage(a)
	input := s.videoInteraction(damage)
	if input != (final || pointer) {
		t.Fatalf("unexpected interaction at %d", i)
	}
	due := s.periodicKeyDue(now, lastKey, damage, input)
	choice := s.pacing.choose(now, true, false, damage, input, i == 0, due)
	if choice == offerFrame {
		submit(i, i == 0 || due)
	} else if choice != skipFrame || final || pointer || i == 0 || s.pacing.pending {
		t.Fatalf("lost a real update at %d, choice=%d", i, choice)
	}
}

func (m *trafficTransition) checkWake(t *testing.T, pixels []byte) {
	t.Helper()
	const w, h = transitionW, transitionH
	n := len(m.refs)
	previous := n - 2
	if m.run.pointer {
		if n < 4 || m.refs[n-2].tick+1 != m.run.seconds*m.fps {
			t.Fatal("missing pointer-only wake")
		}
		previous--
	}
	if n < 3 || len(pixels) != n*w*h || m.refs[n-1].tick != m.run.seconds*m.fps || m.refs[previous].tick > m.fps {
		t.Fatal("incomplete wake history")
	}
	// Compare native Y only, without range conversion. Omit the patch plus
	// a guard band around its edges from the unchanged-background score.
	background := func(i int) float64 {
		want, got := m.refs[i].y, pixels[i*w*h:(i+1)*w*h]
		var count, sse float64
		for j, v := range got {
			x, y := j%w-w/2, j/w-h/2
			if x >= -40 && x < 40 && y >= -16 && y < 16 {
				continue
			}
			diff := float64(v) - float64(want[j])
			sse += diff * diff
			count++
		}
		return 10 * math.Log10(255*255*count/max(sse, 1))
	}
	before, after := background(previous), background(n-1)
	var y float64
	for row := h/2 - 8; row < h/2+8; row++ {
		x := (n-1)*w*h + row*w + w/2 - 16
		for _, v := range pixels[x : x+32] {
			y += float64(v) / (16 * 32)
		}
	}
	t.Logf("NV_WAKE codec=%s uhd=%t second=%d legacy=%t pointer=%t before_db=%.2f after_db=%.2f patch_Y=%.2f", m.run.codec, m.run.uhd, m.run.seconds, m.run.legacy, m.run.pointer, before, after, y)
	if y < 190 || !m.run.legacy && after < before-3 {
		t.Fatalf("wake lost patch or degraded the static background: Y=%.2f PSNR=%.2f -> %.2f", y, before, after)
	}
}
