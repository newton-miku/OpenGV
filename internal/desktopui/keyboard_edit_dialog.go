package desktopui

import (
	"runtime"

	"github.com/egoist/mygo/ui"
	"opengv/internal/shortcut"
)

// A draft belongs to one modal. Only saveKeyboardEdit invokes preference persistence.
type keyboardEditDraft struct {
	open               bool
	action             shortcut.Action
	initial, candidate string
	invalid, saveError string
}

func (a *App) beginKeyboardEdit(action shortcut.Action) {
	if a.keyboardReadOnly() || action < 0 || action >= shortcut.ActionCount || a.Nav != navSettings || a.SettingsTab != settingsKeyboardTab {
		return
	}
	value := displayedBinding(a.Settings.Shortcuts.OrDefaults().Get(action))
	a.keyboardSaveError = ""
	a.keyEditor = keyboardEditDraft{open: true, action: action, initial: value, candidate: value}
}

func (a *App) closeKeyboardEdit() {
	a.keyEditor = keyboardEditDraft{}
	a.keyboardSaveError = ""
}

func (a *App) previewKeyboardChord(chord string) {
	e := &a.keyEditor
	e.candidate, e.invalid, e.saveError = chord, "", ""
	next := a.Settings.Shortcuts.OrDefaults()
	next.Set(e.action, chord)
	if err := next.Validate(); err != nil {
		e.invalid = err.Error()
	}
}

func (a *App) recordKeyboardDraft(ev ui.InputEvent) bool {
	e := &a.keyEditor
	if !e.open || ev.Kind != ui.InputKeyDown || ev.Canceled || a.keyboardReadOnly() {
		return false
	}
	// Let Tab navigate the modal and its native Escape handler cancel from any button.
	if (ev.Key == ui.KeyTab && (ev.Mods == 0 || ev.Mods == ui.Shift)) || (ev.Key == ui.KeyEscape && ev.Mods == 0) {
		return false
	}
	if ev.Repeat {
		return true
	}
	if ev.Key == ui.KeyBackspace && ev.Mods == 0 {
		a.previewKeyboardChord(shortcut.Unbound)
		return true
	}
	switch ev.Code {
	case ui.CodeControlLeft, ui.CodeControlRight, ui.CodeShiftLeft, ui.CodeShiftRight, ui.CodeAltLeft, ui.CodeAltRight:
		return true
	}
	chord, ok := shortcut.FromKey(ev.Mods, ev.Key)
	e.saveError = ""
	if !ok {
		e.invalid = "不支持这个组合，请重新按键。"
		return true
	}
	if note := windowsSystemChordNote(chord); note != "" {
		e.invalid = note + "请选择其他组合。"
		return false // Windows can handle this before the client. Never claim to intercept it.
	}
	a.previewKeyboardChord(chord)
	return true
}

func (a *App) saveKeyboardEdit() {
	e := &a.keyEditor
	if !e.open || a.keyboardReadOnly() || e.invalid != "" || e.candidate == e.initial {
		return
	}
	next := a.Settings.Shortcuts.OrDefaults()
	if displayedBinding(next.Get(e.action)) != e.initial {
		e.invalid = "原键位已变化，请取消后重新编辑。"
		return
	}
	next.Set(e.action, e.candidate)
	if err := next.Validate(); err != nil {
		e.invalid = err.Error()
		return
	}
	if !a.changeKeyboardShortcuts(next, a.Settings.KeyEcho) {
		e.saveError = a.keyboardSaveError
		return
	}
	a.closeKeyboardEdit()
}

// DialogBase owns the full-window scrim, focus containment, Escape and outside-click dismissal.
func (a *App) keyboardEditDialog(c *ui.Context) {
	e := &a.keyEditor
	if !e.open {
		return
	}
	if a.Nav != navSettings || a.SettingsTab != settingsKeyboardTab || a.assistExpanded || a.keyboardReadOnly() ||
		(a.assistConsentOpen && a.pendingAssistance() != nil) || !c.WindowActive() {
		a.closeKeyboardEdit()
		return
	}
	w, h := c.Size()
	panel := ui.DialogBase(c, &e.open, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, .30))
		note := e.invalid
		if note == "" {
			note = e.saveError
		}
		pw, ph := min(float32(470), max(float32(1), w-32)), float32(282)
		if note != "" {
			ph += 34
		}
		// Padding and disabled buttons fall back to the panel on pointer presses.
		// This keeps focus inside the dialog without adding a stop to its tab order.
		panel.TabStop(false).Label(e.action.Label()).Size(pw, min(ph, max(float32(1), h-24))).Radius(8).Clip().Background(colWhite).
			Shadow(0, 10, 28, 0, ui.RGBA(0, 0, 0, .20))
		ui.Column(c).Fill().AlignItems(ui.Stretch).Children(func() {
			ui.Column(c).FillWidth().Grow(1).MinHeight(0).Padding(20, 23, 20, 23).AlignItems(ui.Stretch).Gap(6).Children(func() {
				ui.Text(c, e.action.Label()).FontSize(19).TextColor(colTxt).SingleLine()
				space(c, 3)
				ui.Text(c, "按下组合键以设置快捷键，按 Backspace 清除。").FontSize(13).TextColor(colTxt).FillWidth()
				field := ui.ButtonBase(c.Key("capture")).FillWidth().Grow(1).MinHeight(48).Radius(4).
					Background(colWhite).Border(1, colLine).Center().FocusRingColor(colBlue).
					Label("录入快捷键").InputMethod(false).HandleInput(a.recordKeyboardDraft).AutoFocus()
				if e.candidate == shortcut.Unbound {
					field.Description("当前草稿：未设置")
				} else {
					field.Description("当前草稿：" + e.candidate)
				}
				field.Children(func() { keyboardCaps(c.Key("draft"), e.candidate, true) })
				if note != "" {
					ui.Text(c, note).FillWidth().FontSize(12).TextColor(colQualityError)
				} else if runtime.GOOS == "windows" {
					ui.Text(c, "请避开 Alt+F4（关闭窗口）等系统快捷键。").FillWidth().FontSize(11).TextColor(colTxt2)
				}
			})
			ui.Row(c).FillWidth().Height(78).Shrink(0).PaddingX(23).Gap(8).AlignItems(ui.Center).
				Background(colPage).BorderWidth(1, 0, 0, 0).BorderColor(colLine).Children(func() {
				defaultKey := shortcut.Defaults().Get(e.action)
				keyboardDialogButton(c.Key("save"), "保存", true, e.candidate != e.initial && e.invalid == "", a.saveKeyboardEdit)
				keyboardDialogButton(c.Key("reset"), "重置", false, e.candidate != defaultKey || e.invalid != "", func() { a.previewKeyboardChord(defaultKey) })
				keyboardDialogButton(c.Key("cancel"), "取消", false, true, a.closeKeyboardEdit)
			})
		})
	})
	// WindowActive is appearance. A real keyboard blur also leaves this panel,
	// whereas tabbing between the recorder and footer buttons stays inside it.
	if !e.open || (panel.Valid() && (panel.Dismissed() || panel.FocusLeft())) {
		a.closeKeyboardEdit()
	}
}

func keyboardDialogButton(c *ui.Context, label string, primary, enabled bool, run func()) {
	bg, border, ink := colWhite, colLine, colTxt
	if primary {
		bg, border, ink = colBlueD, colBlueD, colWhite
	}
	if !enabled {
		bg, border, ink = colSide, colLine, colTxt3
		if primary {
			bg = ui.RGB(0xBE, 0xC1, 0xC5)
			border = bg
			ink = colWhite
		}
	}
	b := ui.ButtonBase(c).Grow(1).Basis(0).MinWidth(0).Height(34).Center().Radius(4).Border(1, border).
		Background(bg).Label(label).Disabled(!enabled).FocusRingColor(colBlue).OnClick(run)
	if !enabled {
		b.KeepFocus() // A disabled action must not disarm the recorder or dismiss its draft.
	}
	if enabled && !primary && b.Hovered() {
		b.Background(colBluePale)
	}
	b.Children(func() { ui.Text(c, label).FontSize(14).TextColor(ink).NoWrap().PassThrough() })
}
