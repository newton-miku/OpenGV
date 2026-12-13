package desktopui

import (
	"runtime"
	"testing"

	"github.com/egoist/mygo/ui"
	"opengv/internal/shortcut"
)

func TestKeyboardPlatformSystemChords(t *testing.T) {
	for _, tc := range []struct {
		chord string
		mods  ui.Modifiers
		key   ui.Key
	}{
		{"Alt+F4", ui.Alt, ui.KeyF4},
		{"Alt+Tab", ui.Alt, ui.KeyTab},
		{"Alt+Space", ui.Alt, ui.KeySpace},
		{"Ctrl+Alt+Delete", ui.Ctrl | ui.Alt, ui.KeyDelete},
	} {
		t.Run(tc.chord, func(t *testing.T) {
			defaults := shortcut.Defaults()
			calls := 0
			a := &App{Settings: Settings{Shortcuts: defaults}, OnKeyboardPreferences: func(shortcut.Bindings, bool) error {
				calls++
				return nil
			}}
			w := openKeyboardPage(t, a)
			openKeyboardEditor(t, w, shortcut.Fullscreen)
			if runtime.GOOS == "windows" && (!w.HasText("Alt+F4") || !w.HasText("关闭窗口")) {
				t.Fatal("no warning before recording: Windows may close the native window")
			}
			// Per-platform policy on the real capture widget, never a system key injection.
			w.Key(0, ui.KeyF6)
			w.Key(tc.mods, tc.key)
			w.Frame()
			want := tc.chord
			if runtime.GOOS == "windows" {
				if !w.HasText(tc.chord + " 是 Windows 快捷键") {
					t.Fatal("rejected system chord was not explained")
				}
				tryDisabledSave(t, w) // Must not commit the preceding valid F6 draft instead.
				clickQuality(t, w, "录入快捷键")
				w.Key(0, ui.KeyF4) // Unmodified F4 is a normal key.
				w.Frame()
				want = "F4"
			}
			checkKeyboardDraft(t, w, want, true)
			if calls != 0 || a.Settings.Shortcuts != defaults {
				t.Fatalf("capture wrote preferences: calls=%d bindings=%+v", calls, a.Settings.Shortcuts)
			}
			clickQuality(t, w, "保存")
			if calls != 1 || a.Settings.Shortcuts.Fullscreen != want {
				t.Fatalf("explicit save: calls=%d binding=%q, want %q", calls, a.Settings.Shortcuts.Fullscreen, want)
			}
		})
	}
}

func TestKeyboardWindowsSystemChordInLegacySettings(t *testing.T) {
	old := shortcut.Defaults()
	old.Fullscreen = " Alt + Ctrl + Delete "
	a := &App{Settings: Settings{Shortcuts: old}, OnKeyboardPreferences: func(shortcut.Bindings, bool) error {
		t.Fatal("showing an existing reserved chord must not rewrite preferences")
		return nil
	}}
	w := openKeyboardPage(t, a)
	n := qualityNode(t, w, ui.RoleButton, "设置快捷键：切换全屏")
	note := w.HasText("切换全屏：Ctrl+Alt+Delete 是 Windows 快捷键")
	if n.Disabled || n.Description != "当前快捷键：Ctrl+Alt+Delete" || !w.HasText("Delete") || note != (runtime.GOOS == "windows") || a.Settings.Shortcuts != old {
		t.Fatalf("legacy chord lost or mislabelled: description=%q note=%t binding=%q", n.Description, note, a.Settings.Shortcuts.Fullscreen)
	}
}
