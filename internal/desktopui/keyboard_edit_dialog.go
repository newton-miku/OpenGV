package desktopui

import (
	"runtime"

	s "github.com/egoist/mygo/style"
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
func (a *App) keyboardEditDialog() {
	c := ui.Current()
	e := &a.keyEditor
	ui.Watch(func() bool {
		revision()
		return e.open && (a.Nav != navSettings || a.SettingsTab != settingsKeyboardTab || a.assistExpanded ||
			a.keyboardReadOnly() || (a.assistConsentOpen && a.pendingAssistance() != nil) || !c.WindowActive().Get())
	}, func(cancel, _ bool) {
		if cancel {
			a.closeKeyboardEdit()
			Refresh()
		}
	})
	ui.Show(func() bool { revision(); return e.open }, func() {
		open := ui.NewSignal(true)
		ui.Watch(open.Get, func(show, _ bool) {
			if !show && e.open {
				a.closeKeyboardEdit()
				Refresh()
			}
		})
		ui.DialogBase(open, a.keyboardDialogContent)
	})
}

func (a *App) keyboardDialogContent(back, panel ui.Element) {
	c := ui.Current()
	e := &a.keyEditor
	back.Style(s.Background(s.RGBA(0, 0, 0, .30)))
	note := ui.NewMemo(func() string {
		revision()
		if e.invalid != "" {
			return e.invalid
		}
		return e.saveError
	})
	// Keep the capture field and footer mounted when the candidate changes.
	// Focus can move between them freely. A window blur drops this draft.
	panel.TabStop(false).Label(e.action.Label()).OnFocusLeave(func() {
		if e.open {
			a.closeKeyboardEdit()
			Refresh()
		}
	}).Style(s.Width(func() float32 { return min(470, max(1, c.Size().Get().Width-32)) }),
		s.Height(func() float32 {
			h := float32(282)
			if note.Get() != "" {
				h += 34
			}
			return min(h, max(1, c.Size().Get().Height-24))
		}), s.Radius(8), s.Overflow(s.Clip), s.Background(colWhite), s.Shadow(s.BoxShadow{Y: 10, Blur: 28, Color: s.RGBA(0, 0, 0, .20)}))
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(20, 23, 20, 23), s.Align(s.Stretch), s.Gap(6)).Children(func() {
			ui.Text(e.action.Label()).Style(s.FontSize(19), s.TextColor(colTxt), s.SingleLine(true))
			space(3)
			ui.Text("按下组合键以设置快捷键，按 Backspace 清除。").Style(s.FontSize(13), s.TextColor(colTxt), s.Width(s.Fill))
			field := ui.ButtonBase().Key("capture").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(48), s.Radius(4), s.Background(colWhite), s.BorderWidth(1), s.BorderColor(colLine), s.Align(s.Center), s.Justify(s.Center)).FocusRingColor(colBlue).
				Label("录入快捷键").OnKey(func(k ui.KeyEvent) bool {
				before := *e
				used := a.recordKeyboardDraft(ui.InputEvent{
					Kind: ui.InputKeyDown, Key: k.Key, Code: k.Code, Mods: k.Mods, Physical: k.Physical, Repeat: k.Repeat,
				})
				if *e != before {
					Refresh()
				}
				return used
			}).AutoFocus()
			field.Description(func() string {
				revision()
				if e.candidate == shortcut.Unbound {
					return "当前草稿：未设置"
				}
				return "当前草稿：" + e.candidate
			})
			field.Children(func() {
				ui.DynamicOn(func() string { revision(); return e.candidate }, func(chord string) {
					keyboardCaps(chord, true)
				})
			})
			ui.DynamicOn(note.Get, func(text string) {
				if text != "" {
					ui.Text(text).Style(s.Width(s.Fill), s.FontSize(12), s.TextColor(colQualityError))
				} else if runtime.GOOS == "windows" {
					ui.Text("请避开 Alt+F4（关闭窗口）等系统快捷键。").Style(s.Width(s.Fill), s.FontSize(11), s.TextColor(colTxt2))
				}
			})
		})
		ui.Row().Style(s.Width(s.Fill), s.Height(78), s.NoShrink(true), s.Padding(0, 23, 0, 23), s.Gap(8), s.Align(s.Center), s.Background(colPage), s.BorderColor(colLine), s.BorderWidth(1, 0, 0, 0)).Children(func() {
			defaultKey := shortcut.Defaults().Get(e.action)
			keyboardDialogButton("保存", true, func() bool { return e.candidate != e.initial && e.invalid == "" }, a.saveKeyboardEdit)
			keyboardDialogButton("重置", false, func() bool { return e.candidate != defaultKey || e.invalid != "" }, func() { a.previewKeyboardChord(defaultKey) })
			keyboardDialogButton("取消", false, nil, a.closeKeyboardEdit)
		})
	})
}

func keyboardDialogButton(label string, primary bool, enabled func() bool, run func()) {
	bg, border, ink := colWhite, colLine, colTxt
	off, offBorder, offInk := colSide, colLine, colTxt3
	if primary {
		bg, border, ink = colBlueD, colBlueD, colWhite
		off = s.RGB(0xBE, 0xC1, 0xC5)
		offBorder, offInk = off, colWhite
	}
	disabled := func() bool {
		revision()
		return enabled != nil && !enabled()
	}
	// A disabled button would otherwise clear focus on pointer down and
	// dismiss the draft as though the window had lost focus.
	b := ui.ButtonBase().Key(label).KeepFocus().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Height(34), s.Align(s.Center), s.Justify(s.Center),
		s.Radius(4), s.BorderWidth(1), s.BorderColor(border), s.Background(bg),
		s.Disabled(s.Background(off), s.BorderColor(offBorder))).
		Label(label).Disabled(disabled).FocusRingColor(colBlue).OnClick(action(run))
	if !primary {
		b.Style(s.Hover(s.Background(colBluePale)))
	}
	b.Children(func() {
		ui.Text(label).Style(s.FontSize(14), s.TextColor(ink), s.When(disabled, s.TextColor(offInk)), s.NoWrap(true)).PassThrough(true)
	})
}
