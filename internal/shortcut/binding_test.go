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

func TestChordRejectsInvalidInput(t *testing.T) {
	for _, raw := range []string{"", "Ctrl+", "Shift", "Ctrl+F13", "Super+F", "Other+Q", "+A", "Ctrl++Q", "A+Q"} {
		if _, err := Canonical(raw); err == nil {
			t.Errorf("Canonical accepted %q", raw)
		}
		if _, _, err := ParseToMyGo(raw); err == nil {
			t.Errorf("ParseToMyGo accepted %q", raw)
		}
	}
}

func TestUnboundIsExplicitAndNotAKey(t *testing.T) {
	b := Defaults()
	for a := Action(0); a < ActionCount; a++ {
		b.Set(a, Unbound)
	}
	if err := b.Validate(); err != nil || b.OrDefaults() != b {
		t.Fatalf("explicitly cleared bindings lost: %+v, %v", b.OrDefaults(), err)
	}
	if _, _, err := ParseToMyGo(Unbound); err == nil {
		t.Fatal("unbound marker parsed as a key")
	}
	for _, bad := range []string{"", " " + Unbound + " "} {
		b.Set(Disconnect, bad)
		if err := b.Validate(); err == nil {
			t.Fatalf("%q treated as an explicit clear", bad)
		}
	}
	b.Set(Disconnect, "Ctrl+Alt+F")
	b.Set(ControlBar, "Alt+Ctrl+F")
	if err := b.Validate(); err == nil {
		t.Fatal("unbound actions masked a collision between remaining shortcuts")
	}
}

func TestFromKeyRoundTrip(t *testing.T) {
	for _, mods := range []ui.Modifiers{0, ui.Ctrl, ui.Alt, ui.Shift, ui.Ctrl | ui.Alt, ui.Ctrl | ui.Shift, ui.Alt | ui.Shift, ui.Ctrl | ui.Alt | ui.Shift} {
		for name, key := range supportedKeys {
			chord, ok := FromKey(mods, key)
			if !ok || (mods == 0 && chord != name) {
				t.Fatalf("FromKey(%v, %s) = %q, %v", mods, name, chord, ok)
			}
			gotMods, gotKey, err := ParseToMyGo(chord)
			if err != nil || gotMods != mods || gotKey != key {
				t.Fatalf("round-trip %q: got %v, %v, %v; want %v, %v", chord, gotMods, gotKey, err, mods, key)
			}
		}
	}
	if got, ok := FromKey(ui.Ctrl|ui.Alt|ui.Shift, ui.KeyPageDown); !ok || got != "Ctrl+Alt+Shift+PageDown" {
		t.Fatalf("combined chord = %q, %v", got, ok)
	}
	for _, ev := range []struct {
		mods ui.Modifiers
		key  ui.Key
	}{{ui.Ctrl | ui.Super, ui.KeyA}, {ui.Ctrl, ui.KeyUnknown}} {
		if chord, ok := FromKey(ev.mods, ev.key); ok || chord != "" {
			t.Fatalf("unsupported key event (%v, %v) produced %q", ev.mods, ev.key, chord)
		}
	}
}
