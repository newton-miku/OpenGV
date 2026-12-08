package shortcut

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestShortcutCanonicalModifiersAndConflicts(t *testing.T) {
	got, err := Canonical(" Shift + Alt + Ctrl + X ")
	if err != nil || got != "Ctrl+Alt+Shift+X" {
		t.Fatalf("canonical = %q, error = %v", got, err)
	}
	mods, key, err := ParseToMyGo(" Alt + Ctrl + F ")
	if err != nil || mods != ui.Ctrl|ui.Alt || key != ui.KeyF {
		t.Fatalf("parsed = %v %v, error = %v", mods, key, err)
	}
	b := Defaults()
	b.NextDisplay = "Alt+Ctrl+F"
	if b.Validate() == nil {
		t.Fatal("accepted duplicate physical chord with reordered modifiers")
	}
	for _, text := range []string{"Ctrl+Ctrl+F", "Unknown+F", "Ctrl+", "F+Alt"} {
		if _, _, err := ParseToMyGo(text); err == nil {
			t.Errorf("parsed invalid chord %q", text)
		}
	}
}
