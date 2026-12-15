package desktopui

import (
	"image"
	"image/color"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// Stock Tester.Move always builds a frame. The input-test overlay can also
// check the invalidations a real window would receive, with the same events.
func TestSessionPassivePointerAppWindow(t *testing.T) {
	v := &AppWindowView{OnText: func(string) {}}
	s := &v.Surface
	pic := image.NewRGBA(image.Rect(0, 0, 2, 2))
	bitmap := ui.NewBitmap(pic)
	s.Frame, s.FrameWidth, s.FrameHeight = bitmap, 2, 2
	moves, builds := 0, 0
	s.OnInput = func(in SessionInput) bool {
		if in.Event.Kind == ui.InputPointerMove {
			moves++
		}
		return true
	}
	var services ui.Services
	w := ui.NewTester(func(c *ui.Context) {
		builds++
		services = c.Services()
		v.View(c)
	}, 400, 240)
	w.SetFocused(true)
	move := w.Move
	probe, onDemand := any(w).(interface{ MoveOnDemand(float32, float32) })
	if onDemand {
		move = probe.MoveOnDemand
	}
	video, paintOnly := any(services).(interface{ VideoChanged(bool) })
	tick := func(red byte) {
		t.Helper()
		for i := 0; i < len(pic.Pix); i += 4 {
			pic.Pix[i], pic.Pix[i+3] = red, 255
		}
		bitmap.Update(pic)
		if paintOnly {
			video.VideoChanged(true)
			w.Advance(17 * time.Millisecond)
		} else {
			w.Frame()
		}
		if got := w.Image().RGBAAt(180, 185); got != (color.RGBA{R: red, A: 255}) {
			t.Fatalf("video did not update: got %v, want red=%d", got, red)
		}
	}
	move(120, 150)
	tick(0)
	first := builds
	for i := range 32 {
		move(float32(130+i), 150)
	}
	if moves != 0 || onDemand && builds != first {
		t.Fatalf("before click: moves=%d builds=%d", moves, builds-first)
	}

	w.ClickAt(200, 120)
	s.appKeys.shape = ui.CursorText
	w.Compose("ni", 2)
	caret, ok := w.TextCaret()
	if !ok {
		t.Fatal("missing IME caret")
	}
	first, before := builds, moves
	for i := range 32 {
		start := builds
		move(float32(130+i), 150)
		if onDemand && builds != start {
			t.Fatalf("passive move requested a build at %d", i)
		}
		tick(byte(255 * (1 - i%2)))
	}
	if onDemand && paintOnly {
		t.Logf("32 frames during composition: %d builds, %d moves", builds-first, moves-before)
		if builds != first {
			t.Fatal("video after passive move rebuilt the view")
		}
	}
	if moves-before != 32 || w.Cursor() != ui.CursorText || v.barVisible || w.FramePending() {
		t.Fatal("motion lost or invalidated the surface", moves-before, w.Cursor(), v.barVisible)
	}
	move(20, 150)
	if w.Cursor() != ui.CursorDefault {
		t.Fatal("remote cursor in letterbox")
	}
	move(200, 150)
	if got, ok := w.TextCaret(); !ok || got != caret || !w.HasText("ni") || w.Cursor() != ui.CursorText {
		t.Fatal("motion disturbed local composition or cursor", got, w.Cursor())
	}
	move(200, 12)
	if !v.barVisible || w.Cursor() != ui.CursorText {
		t.Fatal("top strip lost the controls or remote cursor")
	}
	first = builds
	move(215, 12)
	tick(255)
	if onDemand && paintOnly && builds != first {
		t.Fatal("movement within the strip rebuilt the toolbar")
	}
	w.ClickAt(215, 12)
	move(200, 150)
	if v.barVisible || !s.inputArmed {
		t.Fatal("the reveal strip intercepted a remote click")
	}
	first = builds
	move(201, 150)
	if onDemand && builds != first {
		t.Fatal("release left pointer tracking enabled")
	}
}

func TestAppWindowMotionHotArea(t *testing.T) {
	p, w := newAppKeyProbe(true)
	frame := p.Surface.Frame
	p.Surface.Frame = nil
	w.Frame()
	if _, ok := w.Find("关闭本地窗口"); !ok || !p.barVisible || w.FramePending() {
		t.Fatal("an app without video must still have local controls")
	}
	p.Surface.Frame = frame
	w.Frame()
	w.Move(430, 10)
	w.ClickAt(430, 10)
	if p.barVisible || !p.Surface.inputArmed {
		t.Fatal("local bar covered a remote tab")
	}
	w.Move(360, 17)
	if p.barVisible {
		t.Fatal("opened below the top edge")
	}
	w.SetWindowActive(false)
	w.Move(360, 4)
	if p.barVisible {
		t.Fatal("inactive window raised local controls")
	}
	w.SetWindowActive(true)
	w.Move(360, 200)
	// The current handler, not a wrapper installed at first build, must
	// receive the move and the click that follows it in the reveal strip.
	var events []ui.InputKind
	p.Surface.OnInput = func(in SessionInput) bool {
		events = append(events, in.Event.Kind)
		return true
	}
	w.Move(360, 12)
	w.ClickAt(360, 12)
	if !slices.Equal(events, []ui.InputKind{ui.InputPointerMove, ui.InputPointerDown, ui.InputPointerUp}) {
		t.Fatal("remote tab click lost or duplicated", events)
	}
	w.Move(510, 5)
	w.Move(510, 48)
	if !p.barVisible {
		t.Fatal("lost the bar while moving toward its buttons")
	}
	w.Move(510, 60)
	w.Move(510, 24)
	if p.barVisible {
		t.Fatal("old hover margin reopened the bar")
	}
	// The strip is reachable even above a letterboxed image. Its cursor
	// still follows the video bounds, not the expanded hover margin.
	p.Surface.appKeys.shape = ui.CursorText
	w.SetSize(720, 620)
	w.Move(360, 12)
	if !p.barVisible || w.Cursor() != ui.CursorDefault {
		t.Fatal("wrong cursor over the top letterbox")
	}
	w.Move(360, 200)
	if p.barVisible || w.Cursor() != ui.CursorText {
		t.Fatal("wrong cursor after returning to the video")
	}
}

func TestAppWindowMotionCapture(t *testing.T) {
	v := &AppWindowView{OnText: func(string) {}}
	s := &v.Surface
	s.Frame, s.FrameWidth, s.FrameHeight = sampleWindowFrame(true), 1080, 792
	var events []SessionInput
	s.OnInput = func(in SessionInput) bool { events = append(events, in); return true }
	w := ui.NewTester(v.View, 800, 528)
	w.SetFocused(true)
	w.ClickAt(400, 230)
	s.appKeys.shape = ui.CursorText
	w.Frame()
	for button := range 3 {
		w.Move(400, 230)
		events = nil
		w.PressButton(button, 400, 230)
		w.Move(400, 12)
		if v.barVisible || w.Cursor() != ui.CursorText {
			t.Fatalf("button %d drag exposed controls or lost cursor", button)
		}
		w.Move(20, 240)
		if w.Cursor() != ui.CursorDefault {
			t.Fatal("captured remote cursor leaked into letterbox")
		}
		w.Move(-10, 240)
		w.ReleaseButton(button, -10, 240)
		want := []ui.InputKind{ui.InputPointerDown, ui.InputPointerMove, ui.InputPointerMove, ui.InputPointerMove, ui.InputPointerUp}
		if len(events) != len(want) {
			t.Fatalf("button %d lost capture: %+v", button, events)
		}
		for i, in := range events {
			if in.Event.Kind != want[i] || in.Event.Button != button || in.Inside != (i < 2) || !in.Inside && in.X != 0 {
				t.Fatalf("button %d event %d: %+v", button, i, in)
			}
		}
	}
	w.Press(360, 230)
	w.SetFocused(false)
	w.SetFocused(true)
	events = nil
	w.Move(340, 225)
	if _, ok := w.TextCaret(); ok || s.inputArmed || len(events) != 0 {
		t.Fatal("blur left the canvas armed")
	}
}
