//go:build windows && opengv_video && !mygo_retained

package bridge

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// Use the same source pointer and paint-only request as the production session.
// Tester.Frame forces a build; Advance drives the actual surface frame path.
func TestPaintOnlyMailbox(t *testing.T) {
	type surface struct{ *Video }
	var drawn, presented atomic.Uint64
	var pool Pool
	image := func(y byte) *Video { return pool.NV12(2, 2, []byte{y, y, y, y, 128, 128}, &drawn, &presented) }
	source := &surface{image(16)}
	var services ui.Services
	builds := 0
	label := "27 ms"
	w := ui.NewTester(func(c *ui.Context) {
		builds++
		services = c.Services()
		ui.Column(c).Fill().Children(func() {
			ui.Image(c, source).Size(64, 64).Fit(ui.FillBox)
			ui.Text(c, label).Cache()
		})
	}, 120, 110)
	if builds == 0 || !w.HasText("27 ms") {
		t.Fatal("view did not mount")
	}
	before := builds
	for i := 0; i < 144; i++ {
		y := byte(235)
		if i%2 == 1 {
			y = 16
		}
		source.Video = image(y)
		services.VideoChanged(true)
		w.Advance(20 * time.Millisecond)
		if white := w.Image().RGBAAt(32, 32).R > 200; white != (y == 235) {
			t.Fatalf("stale frame %d", i)
		}
	}
	if builds != before || drawn.Load() != 145 || w.FramePending() {
		t.Fatalf("builds %d -> %d, draws %d, pending %v", before, builds, drawn.Load(), w.FramePending())
	}
	label = "12 ms"
	services.VideoChanged(false)
	source.Video = image(235)
	services.VideoChanged(true)
	w.Advance(20 * time.Millisecond)
	if builds == before || !w.HasText(label) || w.Image().RGBAAt(32, 32).R < 200 {
		t.Fatal("video masked pending UI update")
	}
	w.SetSize(140, 120)
	w.SetScale(1.5)
	before = builds
	source.Video = image(16)
	services.VideoChanged(true)
	w.Advance(20 * time.Millisecond)
	if builds != before || w.Image().RGBAAt(50, 50).R > 20 || !w.HasText(label) {
		t.Fatal("DPI change lost image or overlay")
	}
}
