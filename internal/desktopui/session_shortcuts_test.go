package desktopui

import (
	"image"
	"testing"

	"github.com/egoist/mygo/ui"
	"opengv/internal/shortcut"
)

func shortcutInputWindow(t *testing.T, s *Session, events *[]ui.InputEvent) *testWindow {
	s.FrameWidth, s.FrameHeight = 32, 32
	s.Frame = ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, s.FrameWidth, s.FrameHeight)))
	s.OnInput = func(in SessionInput) bool {
		if in.Event.Kind == ui.InputKeyDown || in.Event.Kind == ui.InputKeyUp {
			*events = append(*events, in.Event)
		}
		return true
	}
	w := newTestWindow(t, s.View, 960, 640)
	w.SetFocused(true)
	return w
}

func TestSessionConfiguredShortcutEvents(t *testing.T) {
	custom := shortcut.Bindings{Fullscreen: "Alt+F3", NextDisplay: "Shift+N", ControlBar: "Ctrl+H", Disconnect: "Ctrl+Shift+X"}
	for _, tc := range []struct {
		action        shortcut.Action
		mods, oldMods ui.Modifiers
		key, oldKey   ui.Key
	}{
		{shortcut.Fullscreen, ui.Alt, ui.Ctrl | ui.Alt, ui.KeyF3, ui.KeyF},
		{shortcut.NextDisplay, ui.Shift, ui.Ctrl | ui.Alt, ui.KeyN, ui.KeyRight},
		{shortcut.ControlBar, ui.Ctrl, ui.Ctrl | ui.Shift, ui.KeyH, ui.KeyM},
		{shortcut.Disconnect, ui.Ctrl | ui.Shift, ui.Ctrl, ui.KeyX, ui.KeyQ},
	} {
		t.Run(tc.action.Label(), func(t *testing.T) {
			s := &Session{Shortcuts: custom, KeyEcho: true}
			var local [shortcut.ActionCount]int
			s.OnFullscreen = func() { local[shortcut.Fullscreen]++ }
			s.OnSwitchDisplay = func() { local[shortcut.NextDisplay]++ }
			s.OnDisconnect = func() { local[shortcut.Disconnect]++ }
			var forwarded []ui.InputEvent
			w := shortcutInputWindow(t, s, &forwarded)
			w.ClickAt(ui.Point{X: 480, Y: 340})
			if !s.inputArmed {
				t.Fatal("picture click did not arm the input surface")
			}
			// The old chord and a chord with an extra modifier remain ordinary
			// input. In particular, do not reserve a key irrespective of modifiers.
			for _, ordinary := range []struct {
				mods ui.Modifiers
				key  ui.Key
			}{{tc.oldMods, tc.oldKey}, {tc.mods | ui.Alt | ui.Ctrl, tc.key}} {
				w.Key(ordinary.mods, ordinary.key)
				if len(forwarded) != 2 || forwarded[0].Kind != ui.InputKeyDown || forwarded[1].Kind != ui.InputKeyUp || forwarded[0].Key != ordinary.key || forwarded[0].Mods != ordinary.mods {
					t.Fatalf("ordinary %v/%v did not pass both edges: %+v", ordinary.mods, ordinary.key, forwarded)
				}
				forwarded = nil
			}
			if local != ([shortcut.ActionCount]int{}) || s.controlBarHidden || !s.inputArmed {
				t.Fatalf("ordinary input ran a local action: %v, hidden=%t armed=%t", local, s.controlBarHidden, s.inputArmed)
			}
			s.echoText = ""
			w.Key(tc.mods, tc.key)
			w.Frame()
			if s.controlBarHidden {
				local[shortcut.ControlBar]++
			}
			var want [shortcut.ActionCount]int
			want[tc.action] = 1
			if local != want || len(forwarded) != 0 || s.echoText != "" || s.inputArmed {
				t.Fatalf("custom shortcut: local=%v want=%v forwarded=%+v echo=%q armed=%t", local, want, forwarded, s.echoText, s.inputArmed)
			}
		})
	}
}

func TestSessionZeroValueDisconnectEvent(t *testing.T) {
	var calls int
	s := &Session{OnDisconnect: func() { calls++ }}
	w := newTestWindow(t, s.View, 960, 640)
	w.Key(ui.Ctrl, ui.KeyQ)
	if calls != 1 {
		t.Fatalf("Ctrl+Q in a zero-valued binding set: %d callbacks", calls)
	}
}

func TestSessionConfiguredShortcutInControlCenter(t *testing.T) {
	s := &Session{Shortcuts: shortcut.Defaults()}
	s.Shortcuts.Fullscreen = "Ctrl+F4"
	var calls int
	s.OnFullscreen = func() { calls++ }
	w := newTestWindow(t, s.View, 960, 640)
	mediaClick(t, w, "控制中心")
	w.Frame()
	if len(w.menuLabels()) == 0 {
		t.Fatal("control center did not open")
	}
	w.Key(ui.Ctrl|ui.Alt, ui.KeyF)
	if calls != 0 {
		t.Fatal("open control center still handled the old fullscreen shortcut")
	}
	w.Key(ui.Ctrl, ui.KeyF4)
	if calls != 1 {
		t.Fatalf("fullscreen callbacks with the menu open = %d", calls)
	}
}

func TestSessionShortcutReleaseAfterCanvasRearmed(t *testing.T) {
	s := &Session{Shortcuts: shortcut.Defaults()}
	s.Shortcuts.Fullscreen = "F3"
	var local int
	s.OnFullscreen = func() { local++ }
	var sent []ui.InputEvent
	w := shortcutInputWindow(t, s, &sent)
	w.ClickAt(ui.Point{X: 480, Y: 340})
	w.KeyPress(0, ui.KeyF3)
	if local != 1 || len(sent) != 0 || s.inputArmed {
		t.Fatalf("shortcut press: local=%d sent=%v armed=%t", local, sent, s.inputArmed)
	}
	// A press that the window consumed cannot start generating remote edges
	// just because the user clicks the picture before lifting the key.
	w.ClickAt(ui.Point{X: 480, Y: 340})
	w.KeyRepeat(0, ui.KeyF3)
	w.KeyRelease(0, ui.KeyF3)
	if local != 1 || len(sent) != 0 || !s.inputArmed {
		t.Fatalf("repeat/release after rearming: local=%d sent=%v armed=%t", local, sent, s.inputArmed)
	}
	s.Shortcuts.Fullscreen = "Ctrl+F4"
	w.refresh()
	w.Key(0, ui.KeyF3)
	if local != 1 || len(sent) != 2 || sent[0].Kind != ui.InputKeyDown || sent[1].Kind != ui.InputKeyUp {
		t.Fatalf("ordinary F3 after release: local=%d sent=%v", local, sent)
	}
}

func TestSessionShortcutLayoutAndRawKeys(t *testing.T) {
	s := &Session{Shortcuts: shortcut.Defaults()}
	s.Shortcuts.Fullscreen = "Ctrl+S"
	var local int
	s.OnFullscreen = func() { local++ }
	var sent []ui.InputEvent
	w := shortcutInputWindow(t, s, &sent)
	w.ClickAt(ui.Point{X: 480, Y: 340})
	// CodeDown/Up deliver Windows raw edges (unmapped key, lock, modifier),
	// not the named KeyPressed/Released of a shortcut. Do not infer a US key.
	for _, raw := range []ui.KeyCode{ui.CodeControlLeft, ui.CodeCapsLock} {
		w.CodeDown(ui.Ctrl, raw)
		w.CodeUp(0, raw)
		if len(sent) != 2 || sent[0].Code != raw || sent[0].Kind != ui.InputKeyDown || sent[1].Code != raw || sent[1].Kind != ui.InputKeyUp {
			t.Fatalf("lost raw key %v: %+v", raw, sent)
		}
		sent = nil
	}
	// Tester.KeyPress always supplies a logical key. Feed the canvas the
	// physical-only events a non-US layout delivers for ordinary typing.
	w.ctx.Post(func() {
		s.canvasKey(nil, ui.InputKeyDown, ui.KeyEvent{Physical: ui.KeyS})
		s.canvasKey(nil, ui.InputKeyUp, ui.KeyEvent{Physical: ui.KeyS})
	})
	w.Frame()
	if len(sent) != 2 || sent[0].Key != ui.KeyUnknown || sent[0].Physical != ui.KeyS || local != 0 {
		t.Fatalf("plain physical key: local=%d sent=%v", local, sent)
	}
	sent = nil
	// With Ctrl held MyGo resolves that same position to S before dispatch.
	w.KeyPress(ui.Ctrl, ui.KeyS)
	w.KeyRelease(ui.Ctrl, ui.KeyS)
	if local != 1 || len(sent) != 0 {
		t.Fatalf("shortcut on non-US layout: local=%d sent=%v", local, sent)
	}
}

func TestSessionShortcutPressedBeforeCanvasFocus(t *testing.T) {
	s := &Session{Shortcuts: shortcut.Defaults()}
	s.Shortcuts.Fullscreen = "F3"
	var local int
	s.OnFullscreen = func() { local++ }
	var sent []ui.InputEvent
	w := shortcutInputWindow(t, s, &sent)
	w.KeyPress(0, ui.KeyF3) // no element has received focus yet
	w.ClickAt(ui.Point{X: 480, Y: 340})
	w.KeyRelease(0, ui.KeyF3)
	if local != 1 || len(sent) != 0 || !s.inputArmed {
		t.Fatalf("shortcut before focus: local=%d sent=%v armed=%t", local, sent, s.inputArmed)
	}
	// A registered chord without a live action must not claim either edge.
	w.Key(ui.Ctrl, ui.KeyQ) // OnDisconnect is nil
	if len(sent) != 2 || sent[0].Kind != ui.InputKeyDown || sent[1].Kind != ui.InputKeyUp {
		t.Fatalf("disabled disconnect captured ordinary input: %v", sent)
	}
}

func TestSessionClearedShortcutsReachCanvas(t *testing.T) {
	s := &Session{Shortcuts: shortcut.Defaults()}
	for action := shortcut.Action(0); action < shortcut.ActionCount; action++ {
		s.Shortcuts.Set(action, shortcut.Unbound)
	}
	local := func() { t.Fatal("cleared shortcut ran a local action") }
	s.OnFullscreen, s.OnDisconnect, s.OnSwitchDisplay = local, local, local
	var sent []ui.InputEvent
	w := shortcutInputWindow(t, s, &sent)
	w.ClickAt(ui.Point{X: 480, Y: 340})
	for a := shortcut.Action(0); a < shortcut.ActionCount; a++ {
		mods, key, err := shortcut.ParseToMyGo(shortcut.Defaults().Get(a))
		if err != nil {
			t.Fatal(err)
		}
		w.Key(mods, key)
		if len(sent) != 2 || sent[0].Key != key || sent[1].Key != key || sent[0].Kind != ui.InputKeyDown || sent[1].Kind != ui.InputKeyUp || !s.inputArmed || !s.ControlBarVisible() {
			t.Fatalf("cleared %s: remote edges=%v armed=%t", a.Label(), sent, s.inputArmed)
		}
		sent = nil
	}
}

func TestSessionConfiguredShortcutMenu(t *testing.T) {
	s := sampleSession()
	s.OnSwitchDisplay = func() {}
	s.Shortcuts = shortcut.Bindings{Fullscreen: "F6", NextDisplay: "F7", ControlBar: "F8", Disconnect: "F9"}
	full := 0
	s.OnFullscreen = func() { full++ }
	w := newTestWindow(t, s.View, 960, 640)
	if err := w.Click("控制中心"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	for _, hint := range []string{"F6", "F7", "F9"} {
		if !w.HasText(hint) {
			t.Errorf("menu missing configured key %s", hint)
		}
	}
	w.Key(0, ui.KeyF6)
	w.Frame()
	if full != 1 {
		t.Fatalf("fullscreen from open menu ran %d times, want once", full)
	}

	s.Shortcuts.Fullscreen = "F11"
	w.refresh()
	w.Key(0, ui.KeyF6)
	w.Frame()
	if full != 1 {
		t.Fatal("updated bindings still claimed the former fullscreen key")
	}
	w.Key(0, ui.KeyF11)
	w.Frame()
	if full != 2 {
		t.Fatalf("switching to an updated binding ran fullscreen %d times in total, want 2", full)
	}
	if err := w.Click("控制中心"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if !w.HasText("F11") || w.HasText("F6") {
		t.Fatal("fullscreen menu hint kept the old binding")
	}

	s.Shortcuts.Set(shortcut.Fullscreen, shortcut.Unbound)
	w.refresh()
	if w.HasText("F11") || w.HasText(shortcut.Unbound) || !w.HasText("F7") {
		t.Fatal("clearing fullscreen left its hint visible or hid another shortcut")
	}
	if err := w.Click("全屏"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if full != 3 {
		t.Fatalf("mouse action with no shortcut: fullscreen count = %d, want 3", full)
	}
}
