package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
	"opengv/internal/desktopui"
	"opengv/internal/mediapref"
	"opengv/internal/shortcut"
)

// Drive the real page and session view with in-process events: no GUI, OS keyboard,
// account, peer, or real preferences. A successful save must be what the next window uses.
func TestKeyboardRecorderToNewSession(t *testing.T) {
	store := mediapref.KeyboardStore{Path: filepath.Join(t.TempDir(), "prefs.json")}
	var main desktopui.App
	bindKeyboardPreferences(&main, store, nil)
	main.ShowSettings()
	settings := ui.NewTester(main.View, 920, 680)
	settings.SetFocused(true)
	click := func(label string) {
		t.Helper()
		if err := settings.Click(label); err != nil {
			t.Fatal(err)
		}
		settings.Frame()
	}
	click("键盘")
	keys := []ui.Key{ui.KeyF6, ui.KeyF7, ui.KeyF8, ui.KeyF9}
	for i, key := range keys {
		before := main.Settings.Shortcuts
		click("设置快捷键：" + shortcut.Action(i).Label())
		settings.Key(0, key)
		settings.Frame()
		if disk, err := store.Read(); err != nil || disk.Shortcuts.OrDefaults() != before || main.Settings.Shortcuts != before {
			t.Fatalf("action %d leaked an unsaved draft: disk=%+v main=%+v err=%v", i, disk, main.Settings.Shortcuts, err)
		}
		click("保存")
	}
	want := shortcut.Bindings{Fullscreen: "F6", NextDisplay: "F7", ControlBar: "F8", Disconnect: "F9"}
	if read, err := store.Read(); err != nil || read.Shortcuts != want {
		t.Fatalf("recorded shortcuts on disk: %+v, %v", read, err)
	}
	s := desktopui.Session{Displays: []string{"first", "second"}}
	if err := loadSessionKeyboardPreferences(&s, store, nil); err != nil {
		t.Fatal(err)
	}
	var fullscreen, display, disconnect int
	s.OnFullscreen = func() { fullscreen++ }
	s.OnSwitchDisplay = func() { display++ }
	s.OnDisconnect = func() { disconnect++ }
	window := ui.NewTester(s.View, 960, 640)
	window.SetFocused(true)
	for _, key := range keys {
		window.Key(0, key)
		window.Frame()
	}
	if fullscreen != 1 || display != 1 || s.ControlBarVisible() || disconnect != 1 {
		t.Fatalf("new session: fullscreen=%d display=%d bar visible=%t disconnect=%d", fullscreen, display, s.ControlBarVisible(), disconnect)
	}
	// Clearing on disk affects the next session, not the one we just exercised.
	click("设置快捷键：" + shortcut.Fullscreen.Label())
	settings.Key(0, ui.KeyBackspace)
	settings.Frame()
	click("保存")
	reopened := desktopui.Session{}
	if err := loadSessionKeyboardPreferences(&reopened, store, nil); err != nil {
		t.Fatal(err)
	}
	want.Fullscreen = shortcut.Unbound
	if reopened.Shortcuts != want {
		t.Fatalf("new window lost the cleared shortcut or another action: %+v", reopened.Shortcuts)
	}
	reopened.OnFullscreen = func() { t.Fatal("cleared shortcut dispatched fullscreen in the new window") }
	newWindow := ui.NewTester(reopened.View, 960, 640)
	newWindow.SetFocused(true)
	newWindow.Key(0, ui.KeyF6)
	newWindow.Key(ui.Ctrl|ui.Alt, ui.KeyF)
	newWindow.Frame()
	window.Key(0, ui.KeyF6)
	window.Frame()
	// Clear the remaining actions. Reopening an all-cleared record is not a first run.
	for i := shortcut.Action(1); i < shortcut.ActionCount; i++ {
		click("设置快捷键：" + i.Label())
		settings.Key(0, ui.KeyBackspace)
		settings.Frame()
		click("保存")
		want.Set(i, shortcut.Unbound)
	}
	var clearedMain desktopui.App
	bindKeyboardPreferences(&clearedMain, store, nil)
	if err := loadSessionKeyboardPreferences(&reopened, store, nil); err != nil || clearedMain.OnKeyboardPreferences == nil || clearedMain.Settings.Shortcuts != want || reopened.Shortcuts != want {
		t.Fatalf("explicitly cleared bindings reopened as defaults: main=%+v session=%+v err=%v", clearedMain.Settings.Shortcuts, reopened.Shortcuts, err)
	}
	if fullscreen != 2 {
		t.Fatal("clearing a shortcut changed an existing window")
	}
}

func TestExistingEmptyKeyboardFileStaysReadOnly(t *testing.T) {
	s := mediapref.KeyboardStore{Path: filepath.Join(t.TempDir(), "keyboard.json")}
	if err := os.WriteFile(s.Path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	var main desktopui.App
	bindKeyboardPreferences(&main, s, nil)
	if main.KeyboardPreferenceError == "" || main.OnKeyboardPreferences != nil || main.Settings.Shortcuts != shortcut.Defaults() || main.Settings.KeyEcho {
		t.Fatal("truncated keyboard file was treated as a writable first run")
	}
	var session desktopui.Session
	if err := loadSessionKeyboardPreferences(&session, s, nil); err == nil || session.Shortcuts != shortcut.Defaults() || session.KeyEcho {
		t.Fatal("new session must warn and use safe default bindings")
	}
	if b, err := os.ReadFile(s.Path); err != nil || len(b) != 0 {
		t.Fatalf("empty file changed: %q, %v", b, err)
	}
}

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
