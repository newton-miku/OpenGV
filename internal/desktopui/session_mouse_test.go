package desktopui

import (
	"image"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type mouseFixture struct {
	*Session
	w        *testWindow
	events   []SessionInput
	captures []bool
	resets   int
	fail     bool
}

func newMouseFixture(t *testing.T) *mouseFixture {
	s := sampleSession()
	s.FrameWidth, s.FrameHeight = 640, 480
	s.Frame = ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 640, 480)))
	f := &mouseFixture{Session: s}
	s.OnInput = func(in SessionInput) bool { f.events = append(f.events, in); return true }
	s.OnInputReset = func() { f.resets++ }
	s.OnCaptureMouse = func(on bool) bool { f.captures = append(f.captures, on); return !f.fail }
	f.w = newTestWindow(t, s.View, 960, 640)
	f.w.SetFocused(true)
	return f
}

func (f *mouseFixture) scene(game bool) {
	var until time.Time
	if game {
		until = time.Now().Add(time.Minute)
	}
	f.SetMouseScene(true, until)
	f.w.refresh()
}

func TestSmartMouseDesktopMenuAndGame(t *testing.T) {
	f := newMouseFixture(t)
	w := f.w
	w.ClickAt(ui.Point{X: 480, Y: 340})
	if len(f.events) != 2 || f.events[0].Rel || f.events[1].Rel || len(f.captures) != 0 {
		t.Fatal("default desktop did not use absolute coordinates", f.events)
	}
	f.events = nil
	w.Type("本地输入不应提交")
	w.CodeDown(0, ui.CodeKeyW)
	f.scene(true) // switching while W is held must not release or repeat it
	if !f.mouse.captured || w.Cursor() != style.CursorNone || f.resets != 0 || len(f.events) != 1 || f.events[0].Event.Code != ui.CodeKeyW {
		t.Fatal("did not follow remote lock", f.mouse, f.events, f.resets, w.Cursor())
	}
	w.MoveTo(ui.Point{X: 500, Y: 343}) // legacy WM_MOUSEMOVE must not be counted
	f.RawMouse(0, 0)
	for range 500 {
		f.RawMouse(517, -19)
	}
	w.CodeUp(0, ui.CodeKeyW)
	w.RightClickAt(ui.Point{X: 500, Y: 343})
	w.Scroll(ui.Point{X: 500, Y: 343}, 0, 12)
	w.Key(0, ui.KeyEscape) // remote pause menu
	if len(f.events) != 507 {
		t.Fatalf("got %d events; tail: %+v", len(f.events), f.events[max(len(f.events)-7, 0):])
	}
	for _, ev := range f.events[1:501] {
		if !ev.Rel || ev.DX != 517 || ev.DY != -19 || ev.Event.Kind != InputPointerMove {
			t.Fatal("motion scaled, lost or duplicated", ev)
		}
	}
	for i, kind := range []ui.InputKind{ui.InputKeyUp, ui.InputPointerDown, ui.InputPointerUp, InputScroll, ui.InputKeyDown, ui.InputKeyUp} {
		if ev := f.events[501+i]; !ev.Rel || ev.Event.Kind != kind {
			t.Fatalf("bad edge %d: %+v", i, ev)
		}
	}
	if ev := f.events[504]; ev.ScrollDX != 0 || ev.ScrollDY != 12 {
		t.Fatalf("wheel deltas changed in transit: %+v", ev)
	}
	f.scene(false)
	if f.mouse.captured || w.Cursor() == style.CursorNone || !f.inputArmed || f.resets != 0 {
		t.Fatal("menu did not restore pointer")
	}
	f.events = nil
	f.RawMouse(31, 10)
	w.MoveTo(ui.Point{X: 640, Y: 300})
	if len(f.events) != 1 || f.events[0].Rel || f.events[0].X <= 32768 {
		t.Fatal("did not return to absolute motion", f.events)
	}
	f.scene(true)
	if !slices.Equal(f.captures, []bool{true, false, true}) {
		t.Fatal(f.captures)
	}
}

func TestSmartMouseCaptureRequiresForegroundGesture(t *testing.T) {
	for _, reason := range []string{"release", "blur", "switch", "options", "watch", "ended", "expired"} {
		t.Run(reason, func(t *testing.T) {
			f := newMouseFixture(t)
			w := f.w
			f.scene(true)
			w.MoveTo(ui.Point{X: 480, Y: 340})
			w.ClickAt(ui.Point{X: 20, Y: 340})
			f.RawMouse(50, 0)
			if len(f.captures) != 0 || len(f.events) != 0 {
				t.Fatal("acquired on hint/letterbox")
			}
			w.ClickAt(ui.Point{X: 480, Y: 340})
			if !f.mouse.captured || len(f.events) != 0 {
				t.Fatal("first click must only acquire", f.mouse, f.events)
			}
			f.scene(true)
			w.ClickAt(ui.Point{X: 480, Y: 340})
			if len(f.events) != 2 || !f.events[0].Rel || !f.events[1].Rel {
				t.Fatal("next click must reach game", f.events)
			}
			switch reason {
			case "release":
				w.Key(ui.Shift, ui.KeyEscape)
			case "blur":
				w.SetFocused(false)
				w.SetFocused(true)
			case "switch":
				f.DisplayBusy = true
			case "options":
				f.openOptionsPanel()
			case "watch":
				f.ViewOnly = true
			case "ended":
				f.Ended = true
			case "expired":
				f.SetMouseScene(true, time.Now().Add(-time.Second))
			}
			w.refresh()
			f.RawMouse(99, 1)
			f.scene(true)
			if !slices.Equal(f.captures, []bool{true, false}) || f.inputArmed || f.resets != 1 || len(f.events) != 2 {
				t.Fatal("release/rearm", f.captures, f.inputArmed, f.resets, len(f.events))
			}
			if reason == "release" {
				w.ClickAt(ui.Point{X: 480, Y: 340})
				if !f.mouse.captured || len(f.events) != 2 {
					t.Fatal("rearm clicked through")
				}
			}
		})
	}
}

func TestSmartMouseOverridesAndUnavailableDevice(t *testing.T) {
	f := newMouseFixture(t)
	f.setMousePolicy(mouseDesktop)
	f.scene(true)
	f.w.ClickAt(ui.Point{X: 480, Y: 340})
	if f.mouse.captured || len(f.events) != 2 {
		t.Fatal("ignored desktop override")
	}
	f.events = nil
	f.setMousePolicy(mouseGame)
	f.SetMouseScene(false, time.Time{})
	f.w.ClickAt(ui.Point{X: 480, Y: 340})
	if !f.mouse.captured || len(f.events) != 0 {
		t.Fatal("manual game must work with old host")
	}
	f.MouseUnavailable()
	f.w.refresh()
	f.w.ClickAt(ui.Point{X: 480, Y: 340})
	if f.mouse.captured || len(f.events) != 2 || f.events[0].Rel {
		t.Fatal("absolute device fallback")
	}
	f.setMousePolicy(mouseSmart)
	f.fail = true
	f.scene(true)
	f.events = nil
	f.w.ClickAt(ui.Point{X: 480, Y: 340})
	f.scene(true)
	if f.inputArmed || len(f.events) != 0 || !slices.Equal(f.captures, []bool{true, false, true}) {
		t.Fatal("failed capture clicked through or retried", f.captures, f.events)
	}
	f.fail = false
	f.scene(false)
	f.scene(true)
	f.w.ClickAt(ui.Point{X: 480, Y: 340})
	if !f.mouse.captured {
		t.Fatal("failed scene poisoned next game")
	}
}

func TestSmartMouseReleaseAfterSceneChange(t *testing.T) {
	f := newMouseFixture(t)
	f.scene(true)
	f.w.Press(ui.Point{X: 480, Y: 340}, 0)
	f.scene(false)
	f.w.Release(ui.Point{X: 480, Y: 340})
	if len(f.events) != 0 {
		t.Fatal("acquisition click leaked a release", f.events)
	}
	f.scene(true)
	f.w.PressButton(ui.Point{X: 480, Y: 340}, 1, 1)
	f.scene(false)
	f.w.ReleaseButton(ui.Point{X: 480, Y: 340}, 1)
	f.w.ClickAt(ui.Point{X: 480, Y: 340})
	if len(f.events) != 4 || !f.events[0].Rel || !f.events[1].Rel || f.events[2].Rel || f.events[3].Rel {
		t.Fatal("releasing a game button repositioned the menu pointer", f.events)
	}
}

func TestSmartMouseIndependentSurfaceIgnoresDesktopHints(t *testing.T) {
	p, w := newAppKeyProbe(t, true)
	p.Surface.OnCaptureMouse = func(bool) bool { t.Fatal("app acquired desktop mouse"); return false }
	p.Surface.SetMouseScene(true, time.Now().Add(time.Minute))
	w.ClickAt(ui.Point{X: 320, Y: 220})
	w.Type("独立应用")
	if !slices.Equal(p.text, []string{"独立应用"}) {
		t.Fatal(p.text)
	}
}

func TestSmartMousePhysicalDesktopKeyboard(t *testing.T) {
	for _, game := range []bool{false, true} {
		f := newMouseFixture(t)
		f.scene(game)
		w := f.w
		w.ClickAt(ui.Point{X: 480, Y: 340})
		if _, ok := w.TextCaret(); ok {
			t.Fatal("full desktop opened a local IME caret")
		}
		f.events = nil
		w.Compose("ni'hao", 2)
		w.Type("你好")
		w.Command("paste")
		if len(f.events) != 0 {
			t.Fatal("desktop accepted local composition")
		}
		for _, code := range []ui.KeyCode{ui.CodeKeyW, ui.CodeKeyA, ui.CodeKeyS, ui.CodeKeyD, ui.CodeSpace, ui.CodeShiftLeft, ui.CodeControlLeft, ui.CodeTab, ui.CodeEscape, ui.CodeEnter} {
			w.CodeDown(0, code)
			w.CodeUp(0, code)
			if len(f.events) != 2 || f.events[0].Event.Code != code || f.events[1].Event.Code != code || f.events[0].Event.Kind != ui.InputKeyDown || f.events[1].Event.Kind != ui.InputKeyUp {
				t.Fatalf("lost key %v game=%t: %+v", code, game, f.events)
			}
			f.events = nil
		}
	}
}

func TestSmartMouseLateReportBeforeRedraw(t *testing.T) {
	for _, nextGame := range []bool{true, false} {
		f := newMouseFixture(t)
		f.scene(true)
		f.w.ClickAt(ui.Point{X: 480, Y: 340})
		f.w.CodeDown(0, ui.CodeKeyW)
		f.mouse.until = time.Now().Add(-time.Second)
		f.scene(nextGame)
		f.scene(true)
		f.RawMouse(12, 3)
		if f.inputArmed || f.resets != 1 || len(f.events) != 1 || !slices.Equal(f.captures, []bool{true, false}) {
			t.Fatal(nextGame, f.captures, f.resets, f.events)
		}
		f.w.ClickAt(ui.Point{X: 480, Y: 340})
		if !f.mouse.captured || len(f.events) != 1 {
			t.Fatal("recovery click reached remote game")
		}
	}
}

func TestSmartMouseExpiredPress(t *testing.T) {
	f := newMouseFixture(t)
	f.scene(true)
	f.w.ClickAt(ui.Point{X: 480, Y: 340})
	f.mouse.until = time.Now().Add(-time.Second)
	f.w.ClickAt(ui.Point{X: 480, Y: 340})
	if f.inputArmed || f.resets != 1 || len(f.events) != 0 {
		t.Fatal(f.inputArmed, f.resets, f.events)
	}
}
