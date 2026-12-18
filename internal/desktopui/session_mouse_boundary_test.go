package desktopui

import (
	"slices"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func requireRelativeEvents(t *testing.T, got []SessionInput, want ...ui.InputKind) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("want relative events %v, got %+v", want, got)
	}
	for i, kind := range want {
		if !got[i].Rel || got[i].Event.Kind != kind {
			t.Fatalf("event %d: want relative %v, got %+v", i, kind, got[i])
		}
	}
}

func TestSmartMouseHintBeforeRebuild(t *testing.T) {
	f := newMouseFixture(t)
	f.w.ClickAt(ui.Point{X: 480, Y: 320})
	f.events = nil
	// No intervening frame to subscribe to PointerPosition, and no
	// hover transition: the move itself must request the capture frame.
	f.SetMouseScene(true, time.Now().Add(time.Minute))
	f.w.MoveTo(ui.Point{X: 481, Y: 320})
	if !f.mouse.captured || len(f.events) != 0 {
		t.Fatal("move lost capture notification or sent a position", f.captures, f.events)
	}
}

func TestSmartMouseReenterPicture(t *testing.T) {

	for _, tc := range []struct {
		name  string
		enter func(*testWindow)
		want  []ui.InputKind
	}{
		{"move", func(w *testWindow) { w.MoveTo(ui.Point{X: 81, Y: 180}) }, nil},
		{"left", func(w *testWindow) { w.ClickAt(ui.Point{X: 81, Y: 180}) }, nil},
		{"right", func(w *testWindow) { w.RightClickAt(ui.Point{X: 81, Y: 180}) }, []ui.InputKind{ui.InputPointerDown, ui.InputPointerUp}},
		{"wheel", func(w *testWindow) { w.Scroll(ui.Point{X: 81, Y: 180}, 0, 12) }, []ui.InputKind{InputScroll}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, fail := range []bool{false, true} {
				f := newMouseFixture(t)
				f.w.ClickAt(ui.Point{X: 480, Y: 320})
				f.w.MoveTo(ui.Point{X: 24, Y: 340}) // letterbox, still over the same canvas
				f.scene(true)
				if f.mouse.captured || !f.inputArmed {
					t.Fatal("game hint acquired outside the picture or disarmed input")
				}
				f.events, f.fail = nil, fail
				tc.enter(f.w)
				if !slices.Equal(f.captures, []bool{true}) {
					t.Fatal("reentry did not trigger one capture attempt", f.captures)
				}
				if fail {
					if len(f.events) != 0 || f.inputArmed || !f.mouse.fallback {
						t.Fatal("failed acquisition leaked input", f.events)
					}
					continue
				}
				requireRelativeEvents(t, f.events, tc.want...)
				f.events = nil
				f.RawMouse(18, 6)
				requireRelativeEvents(t, f.events, InputPointerMove)
				if f.w.Cursor() != s.CursorNone || f.events[0].DX != 18 || f.events[0].DY != 6 {
					t.Fatal("capture did not take effect on reentry", f.events, f.w.Cursor())
				}
			}
		})
	}
}

func TestSmartMouseExitWhileButtonHeld(t *testing.T) {
	for _, button := range []int{0, 1} {
		f := newMouseFixture(t)
		w := f.w
		f.scene(true)
		if button != 0 {
			w.ClickAt(ui.Point{X: 480, Y: 320}) // acquire before the right-button press
		}
		w.PressButton(ui.Point{X: 480, Y: 320}, button, 1)
		f.events = nil
		f.scene(false)
		w.MoveTo(ui.Point{X: 215, Y: 126})
		w.Scroll(ui.Point{X: 217, Y: 126}, 0, 12)
		w.ReleaseButton(ui.Point{X: 220, Y: 126}, button)
		// The acquisition click has no remote release. A game press has
		// one, even if the release itself also changes the pointer position.
		if button == 0 {
			requireRelativeEvents(t, f.events, InputScroll)
		} else {
			requireRelativeEvents(t, f.events, InputScroll, ui.InputPointerUp)
			if f.events[1].Event.Button != button {
				t.Fatal("wrong game button released", f.events[1])
			}
		}
		f.events = nil
		w.MoveTo(ui.Point{X: 230, Y: 126})
		if len(f.events) != 1 || f.events[0].Rel || f.events[0].Event.Kind != InputPointerMove {
			t.Fatal("normal desktop motion did not resume", f.events)
		}
	}
}

func TestSmartMouseReselectAfterFailure(t *testing.T) {
	for _, mode := range []mousePolicy{mouseGame, mouseSmart} {
		t.Run(mousePolicies[mode], func(t *testing.T) {
			f := newMouseFixture(t)
			w := f.w
			choose := func() {
				t.Helper()
				if err := w.Click("控制中心"); err != nil {
					t.Fatal(err)
				}
				if err := w.chooseMenuItem("外设", "鼠标", mousePolicies[mode]); err != nil {
					t.Fatal(err)
				}
			}
			choose()
			f.scene(true)
			f.fail = true
			w.ClickAt(ui.Point{X: 480, Y: 320})
			f.fail = false
			f.scene(true)
			if !f.mouse.fallback || f.inputArmed || len(f.events) != 0 || !slices.Equal(f.captures, []bool{true}) {
				t.Fatal("failed capture retried or clicked through", f.captures, f.events)
			}
			choose()
			w.MoveTo(ui.Point{X: 480, Y: 320})
			if f.mouse.fallback || f.inputArmed || len(f.captures) != 1 {
				t.Fatal("reselection should clear fallback and wait for a click", f.mouse, f.captures)
			}
			w.ClickAt(ui.Point{X: 480, Y: 320})
			if !f.mouse.captured || !slices.Equal(f.captures, []bool{true, true}) || len(f.events) != 0 {
				t.Fatal("retry did not capture or leaked the click", f.captures, f.events)
			}
		})
	}
}

func TestSmartMouseShiftEscapeOnCaptureFrame(t *testing.T) {
	f := newMouseFixture(t)
	w := f.w
	f.Shortcuts = f.Shortcuts.OrDefaults()
	f.Shortcuts.Fullscreen = "Shift+Escape"
	calls := 0
	f.OnFullscreen = func() { calls++ }
	w.refresh()
	w.ClickAt(ui.Point{X: 480, Y: 320})
	w.HoldModifiers(ui.Shift)
	w.CodeDown(ui.Shift, ui.CodeShiftLeft)
	f.events = nil
	f.scene(true) // capture starts after this frame registers shortcuts
	w.Key(ui.Shift, ui.KeyEscape)
	if !slices.Equal(f.captures, []bool{true, false}) || f.inputArmed || f.resets != 1 || calls != 0 || len(f.events) != 0 {
		t.Fatal("first Shift+Esc must only release capture", f.captures, f.resets, calls, f.events)
	}
	w.KeyRepeat(ui.Shift, ui.KeyEscape)
	if calls != 0 {
		t.Fatal("release repeat ran the shortcut")
	}
	w.Key(ui.Shift, ui.KeyEscape)
	if calls != 1 || len(f.events) != 0 {
		t.Fatal("custom shortcut did not work outside capture", calls, f.events)
	}
}
