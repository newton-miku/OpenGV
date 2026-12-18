package desktopui

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestKeyEchoLabelNamesCombinations(t *testing.T) {
	cases := []struct {
		name string
		ev   ui.InputEvent
		want string
	}{
		{"letter", ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyM}, "M"},
		{"combination", ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyM, Mods: ui.Ctrl | ui.Shift}, "Ctrl+Shift+M"},
		{"digit", ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.Key7}, "7"},
		{"function key", ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyF5}, "F5"},
		{"named key", ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyPageDown, Mods: ui.Alt}, "Alt+PageDown"},
		{"modifier alone", ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyUnknown, Code: ui.CodeControlLeft}, "Ctrl"},
		{"held modifier", ui.InputEvent{Kind: ui.InputKeyDown, Code: ui.CodeControlRight, Mods: ui.Ctrl}, "Ctrl"},
		{"added modifier", ui.InputEvent{Kind: ui.InputKeyDown, Code: ui.CodeShiftLeft, Mods: ui.Ctrl | ui.Shift}, "Ctrl+Shift"},
		{"unnamed key", ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyUnknown, Code: ui.CodeUnknown}, ""},
	}
	for _, c := range cases {
		if got := keyEchoLabel(c.ev); got != c.want {
			t.Fatalf("%s: keyEchoLabel = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestSessionKeyEchoOnlyTracksForwardedPresses(t *testing.T) {
	s := sampleSession()
	press := ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyC, Mods: ui.Ctrl}

	s.echoKey(press)
	if s.echoText != "" {
		t.Fatalf("echo recorded while disabled: %q", s.echoText)
	}
	s.KeyEcho = true
	s.echoKey(ui.InputEvent{Kind: ui.InputKeyUp, Key: ui.KeyC, Mods: ui.Ctrl})
	if s.echoText != "" {
		t.Fatalf("key release echoed: %q", s.echoText)
	}
	s.echoKey(press)
	if s.echoText != "Ctrl+C" {
		t.Fatalf("echo = %q, want Ctrl+C", s.echoText)
	}
	if !s.keyEchoActive(time.Now()) {
		t.Fatal("a fresh press is not shown")
	}
	if s.keyEchoActive(time.Now().Add(keyEchoHold)) {
		t.Fatal("echo outlived its hold")
	}
	s.KeyEcho = false
	if s.keyEchoActive(time.Now()) {
		t.Fatal("disabled echo is still shown")
	}
}

func TestSessionKeyEchoDrawsOverlay(t *testing.T) {
	s := sampleSession()
	s.KeyEcho = true
	s.echoText, s.echoAt = "Ctrl+Shift+M", time.Now()

	w := newTestWindow(t, s.View, 960, 640)
	if !w.HasText("Ctrl+Shift+M") {
		t.Fatalf("overlay missing the combination, got %q", w.Texts())
	}

	s.echoAt = time.Now().Add(-2 * keyEchoHold)
	w = newTestWindow(t, s.View, 960, 640)
	if w.HasText("Ctrl+Shift+M") {
		t.Fatalf("expired overlay still drawn, got %q", w.Texts())
	}
}

func TestSessionKeyEchoClearsOnLocalActions(t *testing.T) {
	s := sampleSession()
	s.KeyEcho = true
	var keys []ui.InputEvent
	w := shortcutInputWindow(t, s, &keys)
	s.OnInput = func(in SessionInput) bool { return in.Event.Key != ui.KeyB }
	w.ClickAt(ui.Point{X: 480, Y: 300})
	w.Key(0, ui.KeyB)
	if s.echoText != "" {
		t.Fatalf("rejected key echoed: %q", s.echoText)
	}
	w.Key(ui.Ctrl, ui.KeyC)
	w.Frame()
	if !w.HasText("Ctrl+C") {
		t.Fatal("accepted local shortcut is missing")
	}
	if err := w.Click("控制中心"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if w.HasText("Ctrl+C") || s.echoText != "" {
		t.Fatal("echo remained after disarming input")
	}
}
