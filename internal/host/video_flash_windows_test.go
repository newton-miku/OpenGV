//go:build ogv_traffic_test

package host

import (
	"os"
	"testing"
	"time"

	"opengv/internal/media"
)

// The DXGI bounds are identical throughout. Only the full pixel comparison
// can distinguish a one-tick visible flash from a thousand empty repaints.
func TestNVTrafficFlash(t *testing.T) {
	if os.Getenv("OGV_TEST_NV_TRAFFIC") != "1" {
		t.Skip("requires the private-texture NVENC fixture")
	}
	for _, codec := range []string{"h264", "hevc", "av1"} {
		t.Run(codec, func(t *testing.T) {
			run := trafficCase{codec: codec, scene: "flash", uhd: os.Getenv("OGV_TEST_NV_TRAFFIC_4K") == "1", seconds: 2, paced: true}
			result := measureTraffic(t, run)
			if result.finalTickBytes == 0 || result.lastFrames < 3 || result.lastFrames > 5 || result.refreshes != 0 {
				t.Fatalf("missing flash, extra IDR or duplicate repaint burst: %+v", result)
			}
		})
	}
}

func (m *trafficTransition) flash(t *testing.T, s *session, i int, now time.Time, submit func(int, bool)) {
	t.Helper()
	last := m.fps * m.run.seconds
	scene, index := 0, i
	switch i {
	case 1, last:
		scene, index = 1, 2 // 140
	case last - 1:
		scene, index = 1, 1 // 220
	}
	same, ok := media.TestRepaint(m.run.uhd, scene, index, true)
	if !ok || same != (i > 1 && i < last-1) {
		t.Fatalf("wrong texture evidence at tick %d", i)
	}
	a := m.full
	if i != 0 {
		x, y := int32(a.Width/2), int32(a.Height/2)
		a.Bounds = [4]int32{x - 32, y - 12, x + 32, y + 12}
	}
	a.Identical = same
	d := s.pacingDamage(a)
	if i > 0 && d.tiny == ([4]int32{}) {
		t.Fatal("unqualified patch")
	}
	if i == last-1 {
		quiet, rep := s.pacing, d
		rep.identical = true
		if quiet.choose(now, true, false, rep, false, false, false) != skipFrame {
			t.Fatal("control repaint would have been sent")
		}
	}
	switch s.pacing.choose(now, true, false, d, false, i == 0, false) {
	case offerFrame:
		submit(i, i == 0)
	case skipFrame:
		if !same || s.pacing.pending {
			t.Fatalf("lost flash or return at tick %d", i)
		}
	default:
		t.Fatal("unexpected replay")
	}
}

func (m *trafficTransition) checkFlash(t *testing.T, pixels []byte) {
	t.Helper()
	const w, h = transitionW, transitionH
	n := len(m.refs)
	if n < 3 || len(pixels) != n*w*h || m.refs[n-1].tick != 2*m.fps || m.refs[n-2].tick != 2*m.fps-1 {
		t.Fatal("flash did not occupy two consecutive outputs")
	}
	var samples [3]float64
	for j := range samples {
		for row := h/2 - 8; row < h/2+8; row++ {
			x := (n-3+j)*w*h + row*w + w/2 - 16
			for _, v := range pixels[x : x+32] {
				samples[j] += float64(v) / (16 * 32)
			}
		}
	}
	t.Logf("NV_FLASH codec=%s uhd=%t Y=%.2f/%.2f/%.2f", m.run.codec, m.run.uhd, samples[0], samples[1], samples[2])
	if samples[0] < 110 || samples[0] > 170 || samples[1] < 190 || samples[2] < 110 || samples[2] > 170 {
		t.Fatal("decoded flash or return missing")
	}
}
