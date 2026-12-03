package desktopui

import (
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

func (a *App) setShortcutDrafts(b shortcut.Bindings) {
	for action := shortcut.Action(0); action < shortcut.ActionCount; action++ {
		a.shortcutDrafts[action] = b.Get(action)
	}
	a.shortcutDraftsReady = true
}

func (a *App) saveShortcutDrafts() {
	var proposed shortcut.Bindings
	for action := shortcut.Action(0); action < shortcut.ActionCount; action++ {
		chord, err := shortcut.Canonical(a.shortcutDrafts[action])
		if err != nil {
			a.keyboardSaveError = action.Label() + "：" + err.Error()
			return
		}
		proposed.Set(action, chord)
	}
	// Validate and persist all four together; even a swap is one edit.
	if a.changeKeyboardShortcuts(proposed, a.Settings.KeyEcho) {
		a.setShortcutDrafts(proposed)
	}
}

func (a *App) settingsKeyboard(c *ui.Context) {
	shortcuts := a.Settings.Shortcuts.OrDefaults()
	readOnly := a.KeyboardPreferenceError != "" || a.OnKeyboardPreferences == nil
	if !readOnly && !a.shortcutDraftsReady {
		a.setShortcutDrafts(shortcuts)
	}

	settingsCard(c, func() {
		ui.Column(c).FillWidth().MinWidth(0).Padding(14, 8).Gap(8).AlignItems(ui.Stretch).Children(func() {
			ui.Text(c, "快捷键").FontSize(15).Bold().TextColor(colTxt)
			if !readOnly {
				ui.Text(c, "编辑后按回车或点保存快捷键，在新会话中生效。").FontSize(11).TextColor(colTxt2)
			}

			for action := shortcut.Action(0); action < shortcut.ActionCount; action++ {
				chord := shortcuts.Get(action)
				ui.Row(c.Key(action.Label())).FillWidth().Gap(10).Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
					ui.Text(c, action.Label()).FontSize(13).TextColor(colTxt).NoWrap()

					if !readOnly {
						ui.TextInputBase(c.Key("chord"), &a.shortcutDrafts[action]).Width(164).MinWidth(70).Shrink(1).Height(32).
							PaddingX(8).Radius(4).Background(colField).FontSize(12).TextColor(colTxt).
							Label(action.Label() + "快捷键").OnChange(func() { a.keyboardSaveError = "" }).OnSubmit(a.saveShortcutDrafts)
					} else {
						ui.Text(c, chord).FontSize(12).Bold().TextColor(colTxt).NoWrap()
					}
				})
			}

			note := a.KeyboardPreferenceError
			if note == "" {
				note = a.keyboardSaveError
			}
			if note != "" {
				ui.Text(c, note).FillWidth().Padding(8).FontSize(12).TextColor(colQualityError)
			}
		})
	})

	space(c, 10)

	settingsCard(c, func() {
		if !readOnly {
			mediaPreferenceRow(c.Key("key-echo"), iconKeyboard, "显示按键提示", "在新会话的本地画面上短暂显示发往远端的按键。输入密码时也可能显示，请注意隐私。", &a.Settings.KeyEcho, func(on bool) {
				a.changeKeyboardShortcuts(a.Settings.Shortcuts.OrDefaults(), on)
			})
		} else {
			mediaPreferenceRow(c.Key("key-echo-ro"), iconKeyboard, "显示按键提示", "在新会话的本地画面上短暂显示发往远端的按键。输入密码时也可能显示，请注意隐私。", &a.Settings.KeyEcho, nil)
		}
	})

	if !readOnly {
		space(c, 10)
		settingsCard(c, func() {
			ui.Row(c).Padding(8).Gap(8).AlignItems(ui.Center).Children(func() {
				mediaDisplayButton(c, "保存快捷键", a.saveShortcutDrafts)
				mediaDisplayButton(c, "恢复默认快捷键", func() {
					defaults := shortcut.Defaults()
					if a.changeKeyboardShortcuts(defaults, a.Settings.KeyEcho) {
						a.setShortcutDrafts(defaults)
					}
				})
			})
		})
	}
}
