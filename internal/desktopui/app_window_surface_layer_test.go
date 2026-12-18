package desktopui

import (
	"image"
	"image/color"
	"image/draw"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestAppWindowSurfaceLayers(t *testing.T) {
	v := &AppWindowView{}
	s := &v.Surface
	s.FrameWidth, s.FrameHeight = 640, 480
	frame := func(bg color.RGBA) {
		img := image.NewRGBA(image.Rect(0, 0, 640, 480))
		draw.Draw(img, img.Bounds(), image.NewUniform(bg), image.Point{}, draw.Src)
		s.Frame = ui.NewBitmap(img)
	}
	frame(color.RGBA{R: 255, A: 255})
	w := newTestWindow(t, v.View, 640, 480)
	w.MoveTo(ui.Point{X: 320, Y: 4})
	w.Frame()
	check := func() {
		t.Helper()
		if got := w.Image().RGBAAt(320, 20); got.B > 150 || got.R > 150 {
			t.Fatalf("missing toolbar: %v", got)
		}
	}
	check()
	if w.FrameRequested() {
		t.Fatal("idle toolbar requested another frame")
	}
	pin, ok := w.Find("置顶")
	if !ok {
		t.Fatal("missing pin")
	}
	x, y := int(pin.X+5), int(pin.Y+pin.H/2)
	before := w.Image().RGBAAt(x, y)
	v.Pinned = true
	w.refresh()
	if w.Image().RGBAAt(x, y) == before {
		t.Fatal("pin state did not repaint over static video")
	}
	frame(color.RGBA{B: 255, A: 255})
	w.refresh()
	check()
	if w.Image().RGBAAt(320, 240).B < 240 {
		t.Fatal("video did not refresh")
	}
	w.MoveTo(ui.Point{X: 320, Y: 240})
	w.Frame()
	if w.Image().RGBAAt(320, 20).B < 240 {
		t.Fatal("toolbar left stale pixels")
	}
	if w.FrameRequested() {
		t.Fatal("idle surface requested another frame")
	}
}

func TestNativeAppWindowSurface(t *testing.T) {
	v := &AppWindowView{}
	s := &v.Surface
	s.NativeVideo = true
	s.FrameWidth, s.FrameHeight = 640, 480
	var lastFit ui.Fit
	var lastScale float32
	layouts := 0
	s.OnVideoLayout = func(top float32, fit ui.Fit, scale float32) {
		if top != 0 {
			t.Errorf("floating toolbar reserved %.1f DIP above the picture", top)
		}
		lastFit, lastScale = fit, scale
		layouts++
	}
	var edges []ui.InputKind
	s.OnInput = func(in SessionInput) bool {
		edges = append(edges, in.Event.Kind)
		return true
	}
	w := newTestWindow(t, v.View, 640, 480)
	w.SetFocused(true)
	if lastFit != ui.Contain || lastScale != 1 {
		t.Fatalf("initial native layout: fit=%v scale=%g", lastFit, lastScale)
	}
	before := layouts
	w.MoveTo(ui.Point{X: 320, Y: 240})
	if v.barVisible || w.Image().RGBAAt(320, 240).A != 0 {
		t.Fatal("app window covered native pixels")
	}
	w.ClickAt(ui.Point{X: 320, Y: 240})
	if len(edges) != 2 || edges[0] != ui.InputPointerDown || edges[1] != ui.InputPointerUp {
		t.Fatalf("native app window did not receive a click: %v", edges)
	}
	w.MoveTo(ui.Point{X: 320, Y: 4})
	if !v.barVisible || w.Image().RGBAAt(320, 20).A == 0 {
		t.Fatal("native app window lost its local toolbar")
	}
	w.MoveTo(ui.Point{X: 320, Y: 240})
	if v.barVisible || w.Image().RGBAAt(320, 20).A != 0 {
		t.Fatal("toolbar left pixels above the native picture")
	}
	if layouts != before {
		t.Fatal("showing the floating toolbar changed the native projection")
	}
	w.Resize(800, 480)
	if layouts == before {
		t.Fatal("app resize did not reach the native presenter")
	}
	w.SetScale(1.5)
	w.SetZoom(1.25)
	if lastFit != ui.Contain || lastScale != 1.875 {
		t.Fatalf("zoomed native layout: fit=%v scale=%g", lastFit, lastScale)
	}
	s.setVideoScale(sessionScaleFill)
	w.refresh()
	if lastFit != ui.Cover || lastScale != 1.875 {
		t.Fatalf("changed native fit: fit=%v scale=%g", lastFit, lastScale)
	}
}
