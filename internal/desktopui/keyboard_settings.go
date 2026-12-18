package desktopui

import (
	"runtime"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"opengv/internal/shortcut"
)

func (a *App) changeKeyboardShortcuts(shortcuts shortcut.Bindings, keyEcho bool) bool {
	if a.KeyboardPreferenceError != "" || a.OnKeyboardPreferences == nil {
		return false
	}
	if err := shortcuts.Validate(); err != nil {
		a.keyboardSaveError = err.Error()
		return false
	}
	if shortcuts != a.Settings.Shortcuts.OrDefaults() || keyEcho != a.Settings.KeyEcho {
		if err := a.OnKeyboardPreferences(shortcuts, keyEcho); err != nil {
			a.keyboardSaveError = "保存失败，已保留原设置：" + err.Error()
			return false
		}
		a.Settings.Shortcuts, a.Settings.KeyEcho = shortcuts, keyEcho
	}
	a.keyboardSaveError = ""
	return true
}

var keyboardLegends = map[string]string{
	"Left": "←", "Right": "→", "Up": "↑", "Down": "↓",
	"PageUp": "PgUp", "PageDown": "PgDn", "Escape": "Esc", "Backspace": "Bksp",
	"BracketLeft": "[", "BracketRight": "]", "Backslash": "\\", "Backquote": "`",
	"Minus": "−", "Equal": "=", "Comma": ",", "Period": ".", "Slash": "/", "Semicolon": ";", "Quote": "'",
}

// Chords are canonical here. This is a recording policy, not a preference-file
// validation rule: an existing binding stays visible and is never rewritten.
func windowsSystemChordNote(chord string) string {
	if runtime.GOOS != "windows" {
		return ""
	}
	var systemAction string
	switch chord {
	case "Alt+F4":
		systemAction = "关闭窗口"
	case "Alt+Tab":
		systemAction = "切换应用"
	case "Alt+Space":
		systemAction = "打开窗口菜单"
	case "Ctrl+Alt+Delete":
		systemAction = "打开安全选项"
	default:
		return ""
	}
	return chord + " 是 Windows 快捷键（" + systemAction + "）。"
}

func (a *App) keyboardReadOnly() bool {
	return a.KeyboardPreferenceError != "" || a.OnKeyboardPreferences == nil
}

// Normalize for presentation and comparison only. Do not rewrite an old preference
// merely because its modifiers were stored in another order.
func displayedBinding(raw string) string {
	if canonical, err := shortcut.Canonical(raw); err == nil {
		return canonical
	}
	return raw
}

var (
	keycapFill = s.RGB(0xE6, 0xF1, 0xFE)
	keycapInk  = s.RGB(0x20, 0x60, 0xB6)
)

// The same glyphs appear in the list and the draft; only the surrounding control differs.
func keyboardCaps(chord string, large bool) {
	if chord == shortcut.Unbound || chord == "" {
		text := "未设置"
		if large {
			text = "请设置快捷键"
		}
		ui.Text(text).Style(s.FontSize(13), s.TextColor(colTxt2), s.NoWrap(true)).PassThrough(true)
		return
	}
	var font, height, pad float32 = 12, 24, 7
	if large {
		font, height, pad = 16, 32, 10
	}
	ui.Row().Style(s.Gap(4), s.Align(s.Center)).PassThrough(true).Children(func() {
		for _, token := range strings.Split(chord, "+") {
			if glyph, found := keyboardLegends[token]; found {
				token = glyph
			}
			ui.Box().Style(s.Height(height), s.MinWidth(height), s.NoShrink(true), s.Padding(0, pad, 0, pad), s.Radius(4), s.Background(keycapFill), s.Align(s.Center), s.Justify(s.Center)).PassThrough(true).Children(func() {
				ui.Text(token).Style(s.FontSize(font), s.TextColor(keycapInk), s.NoWrap(true)).PassThrough(true)
			})
		}
	})
}

func (a *App) keyboardRow(binding shortcut.Action, chord string, narrow, readOnly bool) {
	desc := chord
	if chord == shortcut.Unbound {
		desc = "未设置"
	}
	var row ui.Element
	if narrow {
		row = ui.Column().Style(s.Padding(7, 12), s.Gap(2), s.Align(s.Stretch))
	} else {
		row = ui.Row().Style(s.Padding(5, 20), s.Gap(12), s.Align(s.Center))
	}
	row.Key(binding).Style(s.Width(s.Fill), s.MinHeight(53), s.MinWidth(0)).Children(func() {
		name := ui.Text(binding.Label()).Style(s.FontSize(14), s.TextColor(colTxt), s.SingleLine(true))
		if !narrow {
			name.Style(s.Grow(1), s.Basis(0), s.MinWidth(0))
		}
		keys := ui.Row().Style(s.Gap(5), s.Align(s.Center), s.Justify(s.End))
		if narrow {
			keys.Style(s.Width(s.Fill))
		}
		keys.Children(func() {
			keyboardCaps(chord, false)
			pen := ui.ButtonBase().Key("edit").Style(s.Width(32), s.Height(32), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Radius(5)).
				Label("设置快捷键：" + binding.Label()).
				Tooltip("当前快捷键：" + desc).FocusRingColor(colBlue).Disabled(readOnly)
			ink := colTxt
			if readOnly {
				ink = colTxt3
			} else {
				pen.Group().Style(s.Hover(s.Background(colBluePale)), s.FocusVisible(s.Background(colBluePale)))
			}
			pen.OnClick(action(func() { a.beginKeyboardEdit(binding) })).Children(func() {
				glyph := chromeIcon(iconEdit, 18, ink)
				if !readOnly {
					glyph.Style(s.GroupHover(s.TextColor(keycapInk)), s.GroupFocusWithin(s.TextColor(keycapInk)))
				}
			})
		})
	})
}

func (a *App) settingsKeyboard() {
	c := ui.Current()
	bindings := a.Settings.Shortcuts.OrDefaults()
	readOnly := a.keyboardReadOnly()
	w := c.Size().Get().Width
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(0, 1), s.Gap(9), s.Align(s.Stretch)).Children(func() {
		ui.Text("会话快捷键").Style(s.FontSize(16), s.FontWeight(s.Bold), s.TextColor(colTxt))
		intro := "点右侧铅笔编辑快捷键。保存后仅对新打开的会话生效。"
		if readOnly {
			intro = "当前设置为只读。以下键位用于远程会话窗口。"
		}
		ui.Text(intro).Style(s.Width(s.Fill), s.FontSize(12), s.TextColor(colTxt2))
		ui.Column().Key("key-bindings").Style(s.Width(s.Fill), s.MinWidth(0), s.Align(s.Stretch), s.Radius(7), s.BorderWidth(1), s.BorderColor(colLine), s.Overflow(s.Clip), s.Background(colWhite)).Children(func() {
			for action := shortcut.Action(0); action < shortcut.ActionCount; action++ {
				if action != 0 {
					ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(colLine))
				}
				chord := displayedBinding(bindings.Get(action))
				a.keyboardRow(action, chord, w < 720, readOnly)
				if note := windowsSystemChordNote(chord); note != "" && a.KeyboardPreferenceError == "" {
					ui.Text(action.Label()+"："+note+"已保留原设置。").Style(s.Width(s.Fill), s.Padding(0, 16, 8, 16), s.FontSize(12), s.TextColor(colTxt2))
				}
			}
		})
		note := a.KeyboardPreferenceError
		if note == "" && !a.keyEditor.open {
			note = a.keyboardSaveError
		}
		if note != "" {
			ui.Text(note).Style(s.Width(s.Fill), s.FontSize(12), s.TextColor(colQualityError))
		}
		if !readOnly {
			ui.Row().Style(s.Width(s.Fill), s.Justify(s.End)).Children(func() {
				mediaDisplayButton("恢复默认快捷键", func() { a.changeKeyboardShortcuts(shortcut.Defaults(), a.Settings.KeyEcho) })
			})
		}
		settingsCard(func() {
			var request func(bool)
			if !readOnly {
				request = func(on bool) { a.changeKeyboardShortcuts(a.Settings.Shortcuts.OrDefaults(), on) }
			}
			mediaPreferenceRow(iconKeyboard, "显示按键提示", "在新会话的本地画面上短暂显示发往远端的按键。输入密码时也可能显示，请注意隐私。", &a.Settings.KeyEcho, request)
		})
	})
}
