//go:build windows && mygo_retained

package bridge

import (
	"sync/atomic"
	"testing"

	"github.com/egoist/mygo/internal/imagesrc"
	"github.com/egoist/mygo/internal/scene"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Experimental one-view adapter. Production remains on the immediate UI
// until the session's focus, input and window lifetimes are migrated.
type retainedVideo struct {
	imagesrc.Mark
	current *Video
	refresh func()
}

func (r *retainedVideo) Size() (float32, float32) { return r.current.Size() }
func (r *retainedVideo) Frame(key any, refresh func()) *scene.Image {
	r.refresh = refresh
	return r.current.Frame(key, refresh)
}

func TestRetainedVideoLayer(t *testing.T) {
	imagesrc.Enable()
	var drawn, presented atomic.Uint64
	next := func(y byte) *Video {
		return NV12(2, 2, []byte{y, y, y, y, 128, 128}, &drawn, &presented)
	}
	r := &retainedVideo{current: next(16)}
	value := ui.NewSignal("27 ms")
	mounts, reads := 0, 0
	win := ui.NewTester(func() {
		mounts++
		ui.Column().Children(func() {
			ui.Text(func() string { reads++; return value.Get() })
			ui.Image(func() ui.ImageSource { return r }).Fit(ui.FillBox).Style(style.Width(64), style.Height(64))
		})
	}, 120, 110)
	if r.refresh == nil || drawn.Load() != 1 || !win.HasText("27 ms") {
		t.Fatal("video did not mount")
	}
	if win.Image().RGBAAt(32, 48).R > 20 {
		t.Fatal("first frame was not black")
	}
	before, initial := win.Stats(), reads
	for i := 0; i < 144; i++ {
		y := byte(16)
		if i%2 == 1 {
			y = 235
		}
		r.current = next(y)
		r.refresh()
		win.Frame()
	}
	after := win.Stats()
	if drawn.Load() != 145 || reads != initial || mounts != 1 || after.Bindings != before.Bindings || after.Measured != before.Measured {
		t.Fatalf("frames=%d reads=%d mounts=%d bindings=%d measures=%d", drawn.Load(), reads, mounts, after.Bindings-before.Bindings, after.Measured-before.Measured)
	}
	if win.Image().RGBAAt(32, 48).R < 230 {
		t.Fatal("last frame was not white")
	}
	value.Set("12 ms")
	win.Frame()
	if !win.HasText("12 ms") || drawn.Load() != 145 {
		t.Fatal("static overlay failed")
	}
}
