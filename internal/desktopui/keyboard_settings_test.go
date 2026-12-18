package desktopui

import (
	"errors"
	"testing"

	"github.com/egoist/mygo/ui"
	"opengv/internal/shortcut"
)

func TestKeyboardSettingsSaveAndRetry(t *testing.T) {
	a := &App{Settings: Settings{Shortcuts: shortcut.Defaults(), KeyEcho: false}}
	var calls []struct {
		shortcuts shortcut.Bindings
		echo      bool
	}
	var fail bool
	a.OnKeyboardPreferences = func(shortcuts shortcut.Bindings, echo bool) error {
		calls = append(calls, struct {
			shortcuts shortcut.Bindings
			echo      bool
		}{shortcuts, echo})
		if fail {
			return errors.New("模拟保存错误")
		}
		return nil
	}
	w := basicSettingsWindow(t, a, 560, 740, 1.5)
	mediaClick(t, w, "键盘")

	// Verify that the keyboard tab was opened and shortcut labels are visible
	if !w.HasText("切换全屏") || !w.HasText("切换下一个屏幕") || !w.HasText("显示或隐藏标题栏") || !w.HasText("断开连接") {
		t.Fatal("not all shortcut labels visible")
	}

	// Verify that "显示按键提示" is present
	if !w.HasText("显示按键提示") {
		t.Fatal("key echo label not visible")
	}

	// Switch to general settings and back to verify isolation
	mediaClick(t, w, "常规")
	if w.HasText("显示按键提示") {
		t.Fatal("keyboard controls leaked into general settings")
	}
	mediaClick(t, w, "键盘")

	// Verify callbacks were registered
	if len(calls) > 0 {
		t.Fatalf("unexpected early calls: %d", len(calls))
	}
	// The switch reflects the last successful write; it is not an optimistic toggle.
	fail = true
	w.Scroll(ui.Point{X: 465, Y: 690}, 0, 2200)
	w.Frame()
	clickMediaRect(w, mediaSwitch(t, w, "显示按键提示", false, false))
	w.Frame()
	mediaSwitch(t, w, "显示按键提示", false, false)
	if len(calls) != 1 || !calls[0].echo || calls[0].shortcuts != shortcut.Defaults() || a.Settings.KeyEcho || !w.HasText("保存失败") {
		t.Fatalf("failed echo write: calls=%v echo=%t", calls, a.Settings.KeyEcho)
	}
	fail = false
	clickMediaRect(w, mediaSwitch(t, w, "显示按键提示", false, false))
	w.Frame()
	mediaSwitch(t, w, "显示按键提示", true, false)
	if len(calls) != 2 || !calls[1].echo || a.Settings.Shortcuts != shortcut.Defaults() || a.keyboardSaveError != "" {
		t.Fatalf("echo retry: calls=%v settings=%+v note=%q", calls, a.Settings, a.keyboardSaveError)
	}
}

func TestKeyboardSettingsUnreadable(t *testing.T) {
	a := &App{
		KeyboardPreferenceError: "无法读取键盘设置",
		OnKeyboardPreferences: func(shortcut.Bindings, bool) error {
			t.Fatal("attempted to overwrite unreadable preferences")
			return nil
		},
	}
	w := basicSettingsWindow(t, a, 920, 680, 1)
	mediaClick(t, w, "键盘")
	if !w.HasText(a.KeyboardPreferenceError) {
		t.Fatal("startup error hidden")
	}
	mediaSwitch(t, w, "显示按键提示", false, true)
	assertShortcutReadOnly(t, w, shortcut.Defaults())
}

func assertShortcutReadOnly(t *testing.T, w *testWindow, b shortcut.Bindings) {
	t.Helper()
	for action := shortcut.Action(0); action < shortcut.ActionCount; action++ {
		pen := qualityNode(t, w, ui.RoleButton, "设置快捷键："+action.Label())
		if _, editable := w.AccessByRole(ui.RoleTextField, action.Label()+"快捷键"); editable || !pen.Disabled || pen.Description != "当前快捷键："+displayedBinding(b.Get(action)) {
			t.Fatalf("read-only %s: editable=%t pencil=%+v", action.Label(), editable, pen)
		}
		clickMediaRect(w, pen.Bounds)
		w.Frame()
		checkKeyboardClosed(t, w)
	}
	if w.HasText("保存快捷键") || w.HasText("恢复默认快捷键") {
		t.Fatal("write controls visible in read-only keyboard settings")
	}
}

func TestKeyboardSettingsUnbound(t *testing.T) {
	a := &App{Settings: Settings{Shortcuts: shortcut.Defaults()}}
	w := basicSettingsWindow(t, a, 920, 680, 1)
	mediaClick(t, w, "键盘")
	mediaSwitch(t, w, "显示按键提示", false, true)
	assertShortcutReadOnly(t, w, shortcut.Defaults())
}

func TestKeyboardDraftAcrossFramesAndConflict(t *testing.T) {
	a := &App{Settings: Settings{KeyEcho: true}} // The zero-valued bindings are first-run defaults.
	var attempts []shortcut.Bindings
	fail := true
	a.OnKeyboardPreferences = func(b shortcut.Bindings, echo bool) error {
		if !echo {
			t.Fatal("shortcut editing changed key echo")
		}
		attempts = append(attempts, b)
		if fail {
			return errors.New("磁盘不可写")
		}
		return b.Validate()
	}
	w := openKeyboardPage(t, a)
	openKeyboardEditor(t, w, shortcut.Fullscreen)
	checkKeyboardDraft(t, w, "Ctrl+Alt+F", false)
	w.KeyRepeat(ui.Ctrl, ui.KeyH)
	w.CodeDown(ui.Ctrl, ui.CodeControlLeft)
	w.CodeUp(0, ui.CodeControlLeft)
	w.Frame()
	checkKeyboardDraft(t, w, "Ctrl+Alt+F", false)
	w.Key(0, ui.KeyF6) // A stale valid draft must not slip through after a conflict.
	w.Key(ui.Ctrl, ui.KeyQ)
	w.Frame()
	if !w.HasText("重复") {
		t.Fatal("duplicate chord was not explained")
	}
	tryDisabledSave(t, w)
	clickQuality(t, w, "录入快捷键")
	w.Key(0, ui.KeyF11)
	w.Frame()
	checkKeyboardDraft(t, w, "F11", true)
	if len(attempts) != 0 || a.Settings.Shortcuts != (shortcut.Bindings{}) {
		t.Fatal("merely recording a key wrote the zero-valued preferences")
	}
	want := shortcut.Defaults()
	want.Fullscreen = "F11"
	clickQuality(t, w, "保存")
	checkKeyboardDraft(t, w, "F11", true)
	if len(attempts) != 1 || attempts[0] != want || a.Settings.Shortcuts != (shortcut.Bindings{}) || !w.HasText("保存失败") {
		t.Fatalf("failed save changed live settings or dropped the error: attempts=%+v settings=%+v", attempts, a.Settings)
	}
	fail = false
	clickQuality(t, w, "保存") // Same draft; no need to record the key again.
	checkKeyboardClosed(t, w)
	if len(attempts) != 2 || attempts[1] != want || a.Settings.Shortcuts != want || !w.HasText("F11") || w.HasText("保存失败") {
		t.Fatalf("retry did not commit the original draft: %+v", attempts)
	}
	clickQuality(t, w, "恢复默认快捷键")
	if len(attempts) != 3 || a.Settings.Shortcuts != shortcut.Defaults() {
		t.Fatal("explicit restore-all failed")
	}
}

func TestKeyboardFieldDescribesEffectiveLegacyChord(t *testing.T) {
	old := shortcut.Defaults()
	old.Fullscreen = " Alt + Ctrl + F "
	a := &App{Settings: Settings{Shortcuts: old}, OnKeyboardPreferences: func(shortcut.Bindings, bool) error {
		t.Fatal("displaying a legacy binding must not rewrite preferences")
		return nil
	}}
	w := openKeyboardPage(t, a)
	n := qualityNode(t, w, ui.RoleButton, "设置快捷键：切换全屏")
	if n.Description != "当前快捷键：Ctrl+Alt+F" || a.Settings.Shortcuts != old {
		t.Fatalf("legacy binding: description=%q stored=%q", n.Description, a.Settings.Shortcuts.Fullscreen)
	}
	openKeyboardEditor(t, w, shortcut.Fullscreen)
	w.Key(ui.Ctrl|ui.Alt, ui.KeyF)
	w.Frame()
	checkKeyboardDraft(t, w, "Ctrl+Alt+F", false)
	tryDisabledSave(t, w)
	clickQuality(t, w, "取消")
	if a.Settings.Shortcuts != old {
		t.Fatal("opening the editor rewrote noncanonical storage")
	}
}
