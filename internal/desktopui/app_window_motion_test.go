package desktopui

import (
	"image"
	"image/color"
	"slices"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Count nodes made by retained bindings. Counting calls to View would
// miss any controls that were rebuilt inside a Dynamic.
func TestSessionPassivePointerAppWindow(t *testing.T) {
	v := &AppWindowView{OnText: func(string) {}}
	s := &v.Surface
	bitmap := ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 2, 2)))
	s.Frame, s.FrameWidth, s.FrameHeight = bitmap, 2, 2
	moves := 0
	s.OnInput = func(in SessionInput) bool {
		if in.Event.Kind == InputPointerMove {
			moves++
		}
		return true
	}

	w := newTestWindow(t, v.View, 400, 240)
	w.SetFocused(true)
	tick := func(red byte) {
		t.Helper()
		pic := image.NewRGBA(image.Rect(0, 0, 2, 2))
		for i := 0; i < len(pic.Pix); i += 4 {
			pic.Pix[i], pic.Pix[i+3] = red, 255
		}
		bitmap.Update(pic)
		w.Frame()
		if got := w.Image().RGBAAt(180, 185); got != (color.RGBA{R: red, A: 255}) {
			t.Fatalf("video did not update: got %v, want red=%d", got, red)
		}
	}
	w.MoveTo(ui.Point{X: 120, Y: 150})
	tick(0)
	first := w.Stats().Made
	for i := range 32 {
		w.MoveTo(ui.Point{X: float32(130 + i), Y: 150})
	}
	if moves != 0 || w.Stats().Made != first {
		t.Fatalf("before click: moves=%d new nodes=%d", moves, w.Stats().Made-first)
	}

	w.ClickAt(ui.Point{X: 200, Y: 120})
	s.appKeys.shape = style.CursorText
	w.refresh()
	w.Compose("ni", 2)
	caret, ok := w.TextCaret()
	if !ok {
		t.Fatal("missing IME caret")
	}
	first, before := w.Stats().Made, moves
	for i := range 32 {
		start := w.Stats().Made
		w.MoveTo(ui.Point{X: float32(130 + i), Y: 150})
		if w.Stats().Made != start {
			t.Fatalf("passive move requested a build at %d", i)
		}
		tick(byte(255 * (1 - i%2)))
	}
	t.Logf("32 frames during composition: %d new nodes, %d moves", w.Stats().Made-first, moves-before)
	if w.Stats().Made != first {
		t.Fatal("video after passive move rebuilt the view")
	}
	if moves-before != 32 || w.Cursor() != style.CursorText || v.barVisible || w.FrameRequested() {
		t.Fatal("motion lost or invalidated the surface", moves-before, w.Cursor(), v.barVisible)
	}
	w.MoveTo(ui.Point{X: 20, Y: 150})
	if w.Cursor() != style.CursorDefault {
		t.Fatal("remote cursor in letterbox")
	}
	w.MoveTo(ui.Point{X: 200, Y: 150})
	if got, ok := w.TextCaret(); !ok || got != caret || !w.HasText("ni") || w.Cursor() != style.CursorText {
		t.Fatal("motion disturbed local composition or cursor", got, w.Cursor())
	}
	w.MoveTo(ui.Point{X: 200, Y: 12})
	if !v.barVisible || w.Cursor() != style.CursorText {
		t.Fatal("top strip lost the controls or remote cursor")
	}
	first = w.Stats().Made
	w.MoveTo(ui.Point{X: 215, Y: 12})
	tick(255)
	if w.Stats().Made != first {
		t.Fatal("movement within the strip rebuilt the toolbar")
	}
	w.ClickAt(ui.Point{X: 215, Y: 12})
	w.MoveTo(ui.Point{X: 200, Y: 150})
	if v.barVisible || !s.inputArmed {
		t.Fatal("the reveal strip intercepted a remote click")
	}
	first = w.Stats().Made
	w.MoveTo(ui.Point{X: 201, Y: 150})
	if w.Stats().Made != first {
		t.Fatal("release left pointer tracking enabled")
	}
}

func TestAppWindowMotionHotArea(t *testing.T) {
	p, w := newAppKeyProbe(t, true)
	frame := p.Surface.Frame
	p.Surface.Frame = nil
	w.refresh()
	if _, ok := w.Find("关闭本地窗口"); !ok || !p.barVisible || w.FrameRequested() {
		t.Fatal("an app without video must still have local controls")
	}
	p.Surface.Frame = frame
	w.refresh()
	w.MoveTo(ui.Point{X: 430, Y: 10})
	w.ClickAt(ui.Point{X: 430, Y: 10})
	if p.barVisible || !p.Surface.inputArmed {
		t.Fatal("local bar covered a remote tab")
	}
	w.MoveTo(ui.Point{X: 360, Y: 17})
	if p.barVisible {
		t.Fatal("opened below the top edge")
	}
	w.SetWindowActive(false)
	w.MoveTo(ui.Point{X: 360, Y: 4})
	if p.barVisible {
		t.Fatal("inactive window raised local controls")
	}
	w.SetWindowActive(true)
	w.MoveTo(ui.Point{X: 360, Y: 200})
	// The current handler, not a wrapper installed at first build, must
	// receive the move and the click that follows it in the reveal strip.
	var events []ui.InputKind
	p.Surface.OnInput = func(in SessionInput) bool {
		events = append(events, in.Event.Kind)
		return true
	}
	w.MoveTo(ui.Point{X: 360, Y: 12})
	w.ClickAt(ui.Point{X: 360, Y: 12})
	if !slices.Equal(events, []ui.InputKind{InputPointerMove, ui.InputPointerDown, ui.InputPointerUp}) {
		t.Fatal("remote tab click lost or duplicated", events)
	}
	w.MoveTo(ui.Point{X: 510, Y: 5})
	w.MoveTo(ui.Point{X: 510, Y: 48})
	if !p.barVisible {
		t.Fatal("lost the bar while moving toward its buttons")
	}
	w.MoveTo(ui.Point{X: 510, Y: 60})
	w.MoveTo(ui.Point{X: 510, Y: 24})
	if p.barVisible {
		t.Fatal("old hover margin reopened the bar")
	}
	// The strip is reachable even above a letterboxed image. Its cursor
	// still follows the video bounds, not the expanded hover margin.
	p.Surface.appKeys.shape = style.CursorText
	w.refresh()
	w.Resize(720, 620)
	w.MoveTo(ui.Point{X: 360, Y: 12})
	if !p.barVisible || w.Cursor() != style.CursorDefault {
		t.Fatal("wrong cursor over the top letterbox")
	}
	w.MoveTo(ui.Point{X: 360, Y: 200})
	if p.barVisible || w.Cursor() != style.CursorText {
		t.Fatal("wrong cursor after returning to the video")
	}
}

func TestAppWindowMotionCapture(t *testing.T) {
	v := &AppWindowView{OnText: func(string) {}}
	s := &v.Surface
	s.Frame, s.FrameWidth, s.FrameHeight = sampleWindowFrame(true), 1080, 792
	var events []SessionInput
	s.OnInput = func(in SessionInput) bool { events = append(events, in); return true }
	w := newTestWindow(t, v.View, 800, 528)
	w.SetFocused(true)
	w.ClickAt(ui.Point{X: 400, Y: 230})
	s.appKeys.shape = style.CursorText
	w.refresh()
	for button := range 3 {
		w.MoveTo(ui.Point{X: 400, Y: 230})
		events = nil
		w.PressButton(ui.Point{X: 400, Y: 230}, button, 1)
		w.MoveTo(ui.Point{X: 400, Y: 12})
		if v.barVisible || w.Cursor() != style.CursorText {
			t.Fatalf("button %d drag exposed controls or lost cursor", button)
		}
		w.MoveTo(ui.Point{X: 20, Y: 240})
		if w.Cursor() != style.CursorDefault {
			t.Fatal("captured remote cursor leaked into letterbox")
		}
		w.MoveTo(ui.Point{X: -10, Y: 240})
		w.ReleaseButton(ui.Point{X: -10, Y: 240}, button)
		want := []ui.InputKind{ui.InputPointerDown, InputPointerMove, InputPointerMove, InputPointerMove, ui.InputPointerUp}
		if len(events) != len(want) {
			t.Fatalf("button %d lost capture: %+v", button, events)
		}
		for i, in := range events {
			if in.Event.Kind != want[i] || in.Event.Button != button || in.Inside != (i < 2) || !in.Inside && in.X != 0 {
				t.Fatalf("button %d event %d: %+v", button, i, in)
			}
		}
	}
	w.Press(ui.Point{X: 360, Y: 230}, 0)
	w.SetFocused(false)
	w.SetFocused(true)
	events = nil
	w.MoveTo(ui.Point{X: 340, Y: 225})
	if _, ok := w.TextCaret(); ok || s.inputArmed || len(events) != 0 {
		t.Fatal("blur left the canvas armed")
	}
}
