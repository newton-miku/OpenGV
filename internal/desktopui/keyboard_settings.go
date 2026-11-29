package desktopui

import (
	"github.com/egoist/mygo/ui"
	"opengv/internal/shortcut"
)

func (a *App) changeKeyboardShortcuts(shortcuts shortcut.Bindings, keyEcho bool) {
	if a.KeyboardPreferenceError != "" || a.OnKeyboardPreferences == nil || (shortcuts == a.Settings.Shortcuts && keyEcho == a.Settings.KeyEcho) {
		return
	}
	if err := a.OnKeyboardPreferences(shortcuts, keyEcho); err != nil {
		a.keyboardSaveError = "保存失败，已保留原设置：" + err.Error()
		return
	}
	a.Settings.Shortcuts, a.Settings.KeyEcho = shortcuts, keyEcho
	a.keyboardSaveError = ""
}

func (a *App) settingsKeyboard(c *ui.Context) {
	shortcuts := a.Settings.Shortcuts.OrDefaults()
	readOnly := a.KeyboardPreferenceError != "" || a.OnKeyboardPreferences == nil

	settingsCard(c, func() {
		ui.Column(c).FillWidth().MinWidth(0).Padding(14, 8).Gap(8).AlignItems(ui.Stretch).Children(func() {
			ui.Text(c, "快捷键").FontSize(15).Bold().TextColor(colTxt)

			for action := shortcut.Action(0); action < shortcut.ActionCount; action++ {
				chord := shortcuts.Get(action)
				ui.Row(c.Key(action.Label())).FillWidth().Gap(10).Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
					ui.Text(c, action.Label()).FontSize(13).TextColor(colTxt).NoWrap()

					if !readOnly {
						chordValue := chord
						ui.TextInputBase(c.Key("shortcut-"+action.Label()), &chordValue).FillWidth().Height(32).FontSize(12).Radius(4).Background(colField).Children(func() {})
						if chordValue != chord {
							if canonical, err := shortcut.Canonical(chordValue); err == nil {
								newBindings := shortcuts
								newBindings.Set(action, canonical)
								if err := newBindings.Validate(); err == nil {
									a.changeKeyboardShortcuts(newBindings, a.Settings.KeyEcho)
								}
							}
						}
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
				a.changeKeyboardShortcuts(a.Settings.Shortcuts, on)
			})
		} else {
			mediaPreferenceRow(c.Key("key-echo-ro"), iconKeyboard, "显示按键提示", "在新会话的本地画面上短暂显示发往远端的按键。输入密码时也可能显示，请注意隐私。", &a.Settings.KeyEcho, nil)
		}
	})

	if !readOnly {
		space(c, 10)
		settingsCard(c, func() {
			btn := ui.ButtonBase(c).FillWidth().Height(32).Radius(4).Label("恢复默认快捷键").OnClick(func() {
				a.changeKeyboardShortcuts(shortcut.Defaults(), a.Settings.KeyEcho)
			})
			btn.Children(func() { ui.Text(c, "恢复默认快捷键").FontSize(12).TextColor(colTxt).NoWrap().PassThrough() })
		})
	}
}
