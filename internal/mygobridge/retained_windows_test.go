//go:build windows && mygo_retained

package bridge

import (
	"sync/atomic"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestRetainedVideoLayer(t *testing.T) {
	var drawn atomic.Uint64
	r := &RetainedVideo{}
	if !r.Publish(retainedNV12(16, &drawn)) {
		t.Fatal("first frame rejected")
	}
	value := ui.NewSignal("27 ms")
	mounts, reads := 0, 0
	win := ui.NewTester(func() {
		mounts++
		ui.Column().Children(func() {
			ui.Text(func() string { reads++; return value.Get() })
			ui.Image(func() ui.ImageSource { return r }).Fit(ui.FillBox).Style(style.Width(64), style.Height(64))
		})
	}, 120, 110)
	t.Cleanup(win.Close)
	t.Cleanup(r.Close)
	if drawn.Load() != 1 || !win.HasText("27 ms") {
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
		if !r.Publish(retainedNV12(y, &drawn)) || !win.FrameRequested() {
			t.Fatalf("frame %d did not request paint", i)
		}
		win.Frame()
	}
	after := win.Stats()
	if drawn.Load() != 145 || reads != initial || mounts != 1 {
		t.Fatalf("frames=%d reads=%d mounts=%d", drawn.Load(), reads, mounts)
	}
	if after.Bindings != before.Bindings || after.Measured != before.Measured || after.Arranged != before.Arranged {
		t.Fatalf("bindings=%d measures=%d arrangements=%d", after.Bindings-before.Bindings, after.Measured-before.Measured, after.Arranged-before.Arranged)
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

func TestRetainedVideoMountEmpty(t *testing.T) {
	r := &RetainedVideo{}
	win := ui.NewTester(func() {
		ui.Image(func() ui.ImageSource { return r }).Fit(ui.FillBox).Style(style.Width(20), style.Height(20))
	}, 32, 32)
	t.Cleanup(win.Close)
	t.Cleanup(r.Close)
	before := win.Stats()
	var drawn atomic.Uint64
	done := make(chan bool)
	go func() { done <- r.Publish(retainedNV12(16, &drawn)) }()
	if !<-done || !win.FrameRequested() || drawn.Load() != 0 {
		t.Fatal("publishing to the empty view should request paint, not draw")
	}
	win.Frame()
	if drawn.Load() != 1 || win.Image().RGBAAt(10, 10).R > 20 {
		t.Fatal("first frame did not reach the empty view")
	}
	after := win.Stats()
	if after.Bindings != before.Bindings || after.Measured != before.Measured || after.Arranged != before.Arranged {
		t.Fatal("the first frame reran bindings or layout")
	}
	// Let the tester drain a post that was already queued at shutdown.
	if !r.Publish(retainedNV12(235, &drawn)) || !win.FrameRequested() {
		t.Fatal("second frame did not request paint")
	}
	r.Close()
	win.Frame()
	if drawn.Load() != 1 || win.FrameRequested() {
		t.Fatal("a stale post drew a frame or rearmed the closed source")
	}
}
