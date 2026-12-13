package desktopui

import (
	"runtime"
	"strings"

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
	keycapFill = ui.RGB(0xE6, 0xF1, 0xFE)
	keycapInk  = ui.RGB(0x20, 0x60, 0xB6)
)

// The same glyphs appear in the list and the draft; only the surrounding control differs.
func keyboardCaps(c *ui.Context, chord string, large bool) {
	if chord == shortcut.Unbound || chord == "" {
		text := "未设置"
		if large {
			text = "请设置快捷键"
		}
		ui.Text(c, text).FontSize(13).TextColor(colTxt2).NoWrap().PassThrough()
		return
	}
	var font, height, pad float32 = 12, 24, 7
	if large {
		font, height, pad = 16, 32, 10
	}
	ui.Row(c).Gap(4).AlignItems(ui.Center).PassThrough().Children(func() {
		for _, token := range strings.Split(chord, "+") {
			if glyph, found := keyboardLegends[token]; found {
				token = glyph
			}
			ui.Box(c).Height(height).MinWidth(height).Shrink(0).PaddingX(pad).Radius(4).
				Background(keycapFill).Center().PassThrough().Children(func() {
				ui.Text(c, token).FontSize(font).TextColor(keycapInk).NoWrap().PassThrough()
			})
		}
	})
}

func (a *App) keyboardRow(c *ui.Context, action shortcut.Action, chord string, narrow, readOnly bool) {
	desc := chord
	if chord == shortcut.Unbound {
		desc = "未设置"
	}
	var row ui.Element
	if narrow {
		row = ui.Column(c).Padding(7, 12).Gap(2).AlignItems(ui.Stretch)
	} else {
		row = ui.Row(c).Padding(5, 20).Gap(12).AlignItems(ui.Center)
	}
	row.FillWidth().MinHeight(53).MinWidth(0).Children(func() {
		name := ui.Text(c, action.Label()).FontSize(14).TextColor(colTxt).SingleLine()
		if !narrow {
			name.Grow(1).Basis(0).MinWidth(0)
		}
		keys := ui.Row(c).Gap(5).AlignItems(ui.Center).Justify(ui.End)
		if narrow {
			keys.FillWidth()
		}
		keys.Children(func() {
			keyboardCaps(c.Key("committed"), chord, false)
			pen := ui.ButtonBase(c.Key("edit")).Size(32, 32).Shrink(0).Center().Radius(5).
				Label("设置快捷键：" + action.Label()).Description("当前快捷键：" + desc).
				Tooltip("编辑快捷键").FocusRingColor(colBlue).Disabled(readOnly)
			ink := colTxt
			if readOnly {
				ink = colTxt3
			} else if pen.Hovered() || pen.FocusVisible() {
				ink = keycapInk
				pen.Background(colBluePale)
			}
			pen.OnClick(func() { a.beginKeyboardEdit(action) }).Children(func() { chromeIcon(c, iconEdit, 18, ink) })
		})
	})
}

func (a *App) settingsKeyboard(c *ui.Context) {
	bindings := a.Settings.Shortcuts.OrDefaults()
	readOnly := a.keyboardReadOnly()
	w, _ := c.Size()
	ui.Column(c).FillWidth().MinWidth(0).Padding(0, 1).Gap(9).AlignItems(ui.Stretch).Children(func() {
		ui.Text(c, "会话快捷键").FontSize(16).Bold().TextColor(colTxt)
		intro := "点右侧铅笔编辑快捷键。保存后仅对新打开的会话生效。"
		if readOnly {
			intro = "当前设置为只读。以下键位用于远程会话窗口。"
		}
		ui.Text(c, intro).FillWidth().FontSize(12).TextColor(colTxt2)
		ui.Column(c.Key("key-bindings")).FillWidth().MinWidth(0).AlignItems(ui.Stretch).
			Radius(7).Border(1, colLine).Clip().Background(colWhite).Children(func() {
			for action := shortcut.Action(0); action < shortcut.ActionCount; action++ {
				if action != 0 {
					ui.Box(c).FillWidth().Height(1).Background(colLine)
				}
				chord := displayedBinding(bindings.Get(action))
				a.keyboardRow(c.Key(action.Label()), action, chord, w < 720, readOnly)
				if note := windowsSystemChordNote(chord); note != "" && a.KeyboardPreferenceError == "" {
					ui.Text(c, action.Label()+"："+note+"已保留原设置。").FillWidth().Padding(0, 16, 8, 16).FontSize(12).TextColor(colTxt2)
				}
			}
		})
		note := a.KeyboardPreferenceError
		if note == "" && !a.keyEditor.open {
			note = a.keyboardSaveError
		}
		if note != "" {
			ui.Text(c, note).FillWidth().FontSize(12).TextColor(colQualityError)
		}
		if !readOnly {
			ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
				mediaDisplayButton(c.Key("restore-all"), "恢复默认快捷键", func() { a.changeKeyboardShortcuts(shortcut.Defaults(), a.Settings.KeyEcho) })
			})
		}
		settingsCard(c, func() {
			var request func(bool)
			if !readOnly {
				request = func(on bool) { a.changeKeyboardShortcuts(a.Settings.Shortcuts.OrDefaults(), on) }
			}
			mediaPreferenceRow(c.Key("key-echo"), iconKeyboard, "显示按键提示", "在新会话的本地画面上短暂显示发往远端的按键。输入密码时也可能显示，请注意隐私。", &a.Settings.KeyEcho, request)
		})
	})
}
