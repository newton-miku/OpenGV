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
	w := ui.NewTester(v.View, 640, 480)
	w.Move(320, 4)
	w.Frame()
	check := func() {
		t.Helper()
		if got := w.Image().RGBAAt(320, 20); got.B > 150 || got.R > 150 {
			t.Fatalf("missing toolbar: %v", got)
		}
	}
	check()
	if w.FramePending() {
		t.Fatal("idle toolbar requested another frame")
	}
	pin, ok := w.Find("置顶")
	if !ok {
		t.Fatal("missing pin")
	}
	x, y := int(pin.X+5), int(pin.Y+pin.H/2)
	before := w.Image().RGBAAt(x, y)
	v.Pinned = true
	w.Frame()
	if w.Image().RGBAAt(x, y) == before {
		t.Fatal("pin state did not repaint over static video")
	}
	frame(color.RGBA{B: 255, A: 255})
	w.Frame()
	check()
	if w.Image().RGBAAt(320, 240).B < 240 {
		t.Fatal("video did not refresh")
	}
	w.Move(320, 240)
	w.Frame()
	if w.Image().RGBAAt(320, 20).B < 240 {
		t.Fatal("toolbar left stale pixels")
	}
	if w.FramePending() {
		t.Fatal("idle surface requested another frame")
	}
}
