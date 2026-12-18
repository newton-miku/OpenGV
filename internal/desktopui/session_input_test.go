package desktopui

import (
	"image"
	"math"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestSessionInputPosition(t *testing.T) {
	for _, tt := range []struct {
		name   string
		w, h   float32
		iw, ih int
		fill   bool
		x, y   float32
		nx, ny int32
		inside bool
	}{
		{"contain center", 1200, 600, 640, 480, false, 600, 300, 32768, 32768, true},
		{"contain letterbox", 1200, 600, 640, 480, false, 100, 300, 0, 32768, false},
		{"cover cropped top", 800, 400, 800, 800, true, 400, 0, 32768, 16384, true},
		{"drag outside", 800, 400, 800, 800, true, 900, 500, 65535, 57343, false},
		{"nonfinite", 800, 400, 800, 800, true, float32(math.NaN()), 0, 0, 0, false},
	} {
		x, y, inside := sessionInputPosition(tt.w, tt.h, tt.iw, tt.ih, tt.fill, tt.x, tt.y)
		if x != tt.nx || y != tt.ny || inside != tt.inside {
			t.Errorf("%s: got (%d,%d,%t), want (%d,%d,%t)", tt.name, x, y, inside, tt.nx, tt.ny, tt.inside)
		}
	}
}

func TestSessionInputRequiresPictureClickAndFocus(t *testing.T) {
	s := sampleSession()
	s.FrameWidth, s.FrameHeight = 640, 480
	s.Frame = ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, s.FrameWidth, s.FrameHeight)))
	s.ShowStats = true
	var events []SessionInput
	resets := 0
	s.OnInput = func(e SessionInput) bool { events = append(events, e); return true }
	s.OnInputReset = func() { resets++ }
	w := newTestWindow(t, s.View, 960, 640)
	w.SetFocused(true)
	w.ClickAt(ui.Point{X: 24, Y: 340})
	w.CodeDown(0, ui.CodeKeyA)
	w.CodeUp(0, ui.CodeKeyA)
	if len(events) != 0 {
		t.Fatalf("letterbox enabled input: %+v", events)
	}

	// The statistics overlay sits here, above the video. It must not capture input.
	w.ClickAt(ui.Point{X: 864, Y: 580})
	if len(events) < 2 || events[0].Event.Kind != ui.InputPointerDown || !events[0].Inside || !s.inputArmed {
		t.Fatalf("video click through statistics did not enable input: %+v, armed=%v", events, s.inputArmed)
	}
	w.CodeDown(0, ui.CodeKeyA)
	if e := events[len(events)-1].Event; e.Kind != ui.InputKeyDown || e.Code != ui.CodeKeyA {
		t.Fatalf("focused key = %+v", e)
	}
	w.SetFocused(false)
	if resets != 1 || s.inputArmed {
		t.Fatalf("blur reset = %d, armed=%v", resets, s.inputArmed)
	}
	w.SetFocused(true)
	count := len(events)
	w.CodeUp(0, ui.CodeKeyA)
	w.CodeDown(0, ui.CodeKeyB)
	w.CodeUp(0, ui.CodeKeyB)
	if len(events) != count {
		t.Fatal("focus alone rearmed the canvas")
	}
	w.ClickAt(ui.Point{X: 480, Y: 340})
	if !s.inputArmed {
		t.Fatal("picture click did not rearm")
	}
}

func TestSessionInputDisarmsOnEnd(t *testing.T) {
	s := sampleSession()
	s.FrameWidth, s.FrameHeight = 640, 480
	s.Frame = ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 640, 480)))
	calls, resets := 0, 0
	s.OnInput = func(SessionInput) bool { calls++; return true }
	s.OnInputReset = func() { resets++ }
	w := newTestWindow(t, s.View, 960, 640)
	w.SetFocused(true)
	w.ClickAt(ui.Point{X: 480, Y: 340})
	w.CodeDown(0, ui.CodeKeyA)
	if calls == 0 || !s.inputArmed {
		t.Fatal("active session never armed")
	}

	// Deliberately retain the old picture while checking the Ended gate.
	s.Ended = true
	before := calls
	w.ClickAt(ui.Point{X: 480, Y: 340})
	w.CodeUp(0, ui.CodeKeyA)
	w.CodeDown(0, ui.CodeKeyB)
	w.CodeUp(0, ui.CodeKeyB)
	if calls != before || s.inputArmed || resets != 1 {
		t.Fatalf("ended session: extra input=%d armed=%t resets=%d", calls-before, s.inputArmed, resets)
	}
}

func TestSessionInputDisabledForViewingAndDuringSwitch(t *testing.T) {
	for _, watch := range []bool{true, false} {
		s := sampleSession()
		s.FrameWidth, s.FrameHeight = 640, 480
		s.Frame = ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 640, 480)))
		s.ViewOnly, s.DisplayBusy = watch, !watch
		calls := 0
		s.OnInput = func(SessionInput) bool { calls++; return true }
		w := newTestWindow(t, s.View, 960, 640)
		w.SetFocused(true)
		w.ClickAt(ui.Point{X: 480, Y: 340})
		w.CodeDown(0, ui.CodeKeyA)
		w.CodeUp(0, ui.CodeKeyA)
		if calls != 0 || s.inputArmed {
			t.Fatalf("disabled input reached callback (watch=%t)", watch)
		}
	}
}
