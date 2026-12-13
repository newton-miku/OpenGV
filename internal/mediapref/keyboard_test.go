package mediapref

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"opengv/internal/shortcut"
)

func TestKeyboardStoreRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config", "keyboard-preferences.json")
	s := KeyboardStore{Path: path}
	if got, err := s.Read(); err != nil || got != (KeyboardPreferences{}) {
		t.Fatalf("missing record: %+v, %v", got, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("read created file: %v", err)
	}
	for _, want := range []KeyboardPreferences{
		{shortcut.Defaults(), false},
		{shortcut.Defaults(), true},
	} {
		if err := s.Save(want); err != nil {
			t.Fatal(err)
		}
		if got, err := (KeyboardStore{Path: path}).Read(); err != nil || got != want {
			t.Fatalf("reopen: got %+v, %v; want %+v", got, err, want)
		}
	}
}

func TestKeyboardStoreExplicitClearsRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keyboard.json")
	store := KeyboardStore{Path: path}
	full := shortcut.Defaults()
	full.Disconnect = "Shift+Ctrl+Q" // Preserve custom legacy spellings.
	partial := full
	partial.Set(shortcut.NextDisplay, shortcut.Unbound)
	all := partial
	for a := shortcut.Action(0); a < shortcut.ActionCount; a++ {
		all.Set(a, shortcut.Unbound)
	}
	for _, tc := range []struct {
		bindings shortcut.Bindings
		version  int
		echo     bool
	}{{full, 2, true}, {partial, 3, true}, {all, 3, false}, {full, 2, false}} {
		want := KeyboardPreferences{Shortcuts: tc.bindings, KeyEcho: tc.echo}
		if err := store.Save(want); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var header struct{ Version int }
		if err := json.Unmarshal(data, &header); err != nil || header.Version != tc.version {
			t.Fatalf("on-disk version = %d, %v; want %d", header.Version, err, tc.version)
		}
		if got, err := (KeyboardStore{Path: path}).Read(); err != nil || got != want {
			t.Fatalf("reopened: %+v, %v; want %+v", got, err, want)
		}
	}
}

func TestKeyboardStorePreservesUnreadableRecords(t *testing.T) {
	const v2 = `{"version":2,"shortcuts":{"fullscreen":"F6","next_display":"F7","control_bar":"F8","disconnect":"F9"},"key_echo":true}`
	v3 := strings.Replace(strings.Replace(v2, `"version":2`, `"version":3`, 1), `"F6"`, `"Unbound"`, 1)
	for _, tc := range []struct{ name, body string }{
		{"v1 missing safe_disconnect", `{"version":1,"key_echo":false}`},
		{"v1 missing key_echo", `{"version":1,"safe_disconnect":true}`},
		{"v1 null safe_disconnect", `{"version":1,"safe_disconnect":null,"key_echo":true}`},
		{"v1 null key_echo", `{"version":1,"safe_disconnect":false,"key_echo":null}`},
		{"future", strings.Replace(v2, `"version":2`, `"version":4`, 1)},
		{"v2 with v3 marker", strings.Replace(v2, `"F6"`, `"Unbound"`, 1)},
		{"v2 missing shortcut", strings.Replace(v2, `"fullscreen":"F6",`, "", 1)},
		{"v2 empty shortcut", strings.Replace(v2, `"F6"`, `""`, 1)},
		{"v2 null shortcut", strings.Replace(v2, `"F6"`, `null`, 1)},
		{"v3 without marker", strings.Replace(v2, `"version":2`, `"version":3`, 1)},
		{"v3 missing shortcut", strings.Replace(v3, `"control_bar":"F8",`, "", 1)},
		{"v3 empty shortcut", strings.Replace(v3, `"F8"`, `""`, 1)},
		{"v3 duplicate chord", strings.Replace(v3, `"F8"`, `"F7"`, 1)},
		{"v3 unknown field", strings.Replace(v3, `"key_echo"`, `"future":true,"key_echo"`, 1)},
		{"v3 trailing record", v3 + ` {}`},
		{"missing field", `{"version":2,"shortcuts":{"fullscreen":"Ctrl+Alt+F"}}`},
		{"unknown field", `{"version":2,"shortcuts":{"fullscreen":"Ctrl+Alt+F","key_echo":false,"future":0}}`},
		{"trailing record", `{"version":2,"shortcuts":{"fullscreen":"Ctrl+Alt+F"},"key_echo":true} {}`},
		{"truncated to zero bytes", ""},
		{"v2 missing echo", `{"version":2,"shortcuts":{"fullscreen":"F6","next_display":"F7","control_bar":"F8","disconnect":"F9"}}`},
		{"v2 null echo", `{"version":2,"shortcuts":{"fullscreen":"F6","next_display":"F7","control_bar":"F8","disconnect":"F9"},"key_echo":null}`},
		{"oversize", strings.Repeat(" ", maxSize+1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := KeyboardStore{Path: filepath.Join(t.TempDir(), "prefs.json")}
			if err := os.WriteFile(s.Path, []byte(tc.body), 0600); err != nil {
				t.Fatal(err)
			}
			if got, err := s.Read(); err == nil || got != (KeyboardPreferences{}) {
				t.Fatalf("invalid read: %+v, %v", got, err)
			}
			if err := s.Save(KeyboardPreferences{Shortcuts: shortcut.Defaults(), KeyEcho: true}); err == nil {
				t.Fatal("invalid record overwritten")
			}
			b, err := os.ReadFile(s.Path)
			if err != nil || string(b) != tc.body {
				t.Fatalf("original record not preserved: %v", err)
			}
		})
	}
}

func TestKeyboardStoreV1Migration(t *testing.T) {
	s := KeyboardStore{Path: filepath.Join(t.TempDir(), "prefs.json")}
	if err := os.WriteFile(s.Path, []byte(`{"version":1,"safe_disconnect":true,"key_echo":false}`), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := s.Read()
	if err != nil {
		t.Fatalf("v1 migration failed: %v", err)
	}
	if got.KeyEcho || got.Shortcuts.Disconnect != "Ctrl+Shift+Q" {
		t.Fatalf("v1 migration incorrect: got %+v", got)
	}
}
