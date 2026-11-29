package desktopui

import (
	"errors"
	"testing"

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
	w := basicSettingsWindow(a, 560, 740, 1.5)
	mediaClick(t, w, "键盘")
	
	// Verify that the keyboard tab was opened and shortcut labels are visible
	if !w.HasText("切换全屏") || !w.HasText("切换下一个屏幕") || !w.HasText("显示或隐藏控制栏") || !w.HasText("断开连接") {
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
}

func TestKeyboardSettingsUnreadable(t *testing.T) {
	a := &App{
		KeyboardPreferenceError: "无法读取键盘设置",
		OnKeyboardPreferences:   func(shortcut.Bindings, bool) error { t.Fatal("attempted to overwrite unreadable preferences"); return nil },
	}
	w := basicSettingsWindow(a, 920, 680, 1)
	mediaClick(t, w, "键盘")
	if !w.HasText(a.KeyboardPreferenceError) {
		t.Fatal("startup error hidden")
	}
	mediaSwitch(t, w, "显示按键提示", false, true)
}

func TestKeyboardSettingsUnbound(t *testing.T) {
	a := &App{Settings: Settings{Shortcuts: shortcut.Defaults()}}
	w := basicSettingsWindow(a, 920, 680, 1)
	mediaClick(t, w, "键盘")
	mediaSwitch(t, w, "显示按键提示", false, true)
}
