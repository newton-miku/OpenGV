package main

import (
	"opengv/internal/desktopui"
	"opengv/internal/mediapref"
	"opengv/internal/shortcut"
	"os"
	"path/filepath"
	"testing"
)

func TestKeyboardPreferencesMainAndSession(t *testing.T) {
	s := mediapref.KeyboardStore{Path: filepath.Join(t.TempDir(), "keyboard.json")}
	var a desktopui.App
	bindKeyboardPreferences(&a, s, nil)
	defaults := shortcut.Defaults()
	if a.KeyboardPreferenceError != "" || a.OnKeyboardPreferences == nil || a.Settings.Shortcuts != defaults || a.Settings.KeyEcho {
		t.Fatal("unexpected first-run settings")
	}
	custom := shortcut.Bindings{Fullscreen: "Ctrl+Alt+S", NextDisplay: "Ctrl+F2", ControlBar: "Shift+F6", Disconnect: "Ctrl+Shift+Q"}
	if err := a.OnKeyboardPreferences(custom, true); err != nil {
		t.Fatal(err)
	}
	var reopened desktopui.App
	bindKeyboardPreferences(&reopened, s, nil)
	if reopened.Settings.Shortcuts != custom || !reopened.Settings.KeyEcho {
		t.Fatal("main window lost saved values")
	}
	var session desktopui.Session
	if err := loadSessionKeyboardPreferences(&session, s, nil); err != nil || session.Shortcuts != custom || !session.KeyEcho {
		t.Fatalf("session initialization: %v", err)
	}
	if err := os.WriteFile(s.Path, []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := reopened.OnKeyboardPreferences(defaults, true); err == nil {
		t.Fatal("save error not propagated")
	}
	bindKeyboardPreferences(&reopened, s, nil)
	if reopened.KeyboardPreferenceError == "" || reopened.OnKeyboardPreferences != nil || reopened.Settings.KeyEcho || reopened.Settings.Shortcuts != defaults {
		t.Fatal("unreadable preferences not surfaced and disabled")
	}
	if err := loadSessionKeyboardPreferences(&session, s, nil); err == nil || session.Shortcuts != defaults || session.KeyEcho {
		t.Fatal("session did not report invalid record with default shortcuts and key echo off")
	}
}
