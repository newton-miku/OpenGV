package desktopui

import (
	"flag"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"opengv/internal/shortcut"
)

var keyboardCandidatePNG = flag.String("keyboard-candidate-preview", "", "optional new PNG of a typed, unsaved combination")

func TestKeyboardPencilShowsCandidateOnlyUntilSaved(t *testing.T) {
	original := shortcut.Defaults()
	writes := 0
	var stored shortcut.Bindings
	a := &App{Settings: Settings{Shortcuts: original}, OnKeyboardPreferences: func(b shortcut.Bindings, echo bool) error {
		writes++
		stored = b
		return nil
	}}
	w := basicSettingsWindow(t, a, 920, 680, 1.5)
	w.SetFocused(true)
	w.SetPreferences(ui.Preferences{Accent: s.RGB(0, 0, 0)})
	clickQuality(t, w, "键盘")
	openKeyboardEditor(t, w, shortcut.Fullscreen)
	w.Key(ui.Ctrl|ui.Alt, ui.KeyF8)
	w.Frame()
	checkKeyboardDraft(t, w, "Ctrl+Alt+F8", true)
	if writes != 0 || a.Settings.Shortcuts != original {
		t.Fatal("preview changed the stored binding before Save")
	}
	writeKeyboardPreview(t, *keyboardCandidatePNG, w.Image())
	clickQuality(t, w, "保存")
	checkKeyboardClosed(t, w)
	if writes != 1 || stored.Fullscreen != "Ctrl+Alt+F8" || a.Settings.Shortcuts.Fullscreen != stored.Fullscreen {
		t.Fatalf("save did not commit exactly this candidate: %d %+v", writes, stored)
	}
}
