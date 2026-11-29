package mediapref

import (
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

func TestKeyboardStorePreservesUnreadableRecords(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"future", `{"version":3,"shortcuts":{"fullscreen":"Ctrl+Alt+F"},"key_echo":true}`},
		{"missing field", `{"version":2,"shortcuts":{"fullscreen":"Ctrl+Alt+F"}}`},
		{"unknown field", `{"version":2,"shortcuts":{"fullscreen":"Ctrl+Alt+F","key_echo":false,"future":0}}`},
		{"trailing record", `{"version":2,"shortcuts":{"fullscreen":"Ctrl+Alt+F"},"key_echo":true} {}`},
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
			if err := s.Save(KeyboardPreferences{}); err == nil {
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
