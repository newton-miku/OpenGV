package desktopui

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"opengv/internal/shortcut"
)

func openKeyboardPage(t *testing.T, a *App) *testWindow {
	t.Helper()
	w := basicSettingsWindow(t, a, 920, 680, 1)
	w.SetFocused(true)
	clickQuality(t, w, "键盘")
	return w
}

func openKeyboardEditor(t *testing.T, w *testWindow, action shortcut.Action) {
	t.Helper()
	clickQuality(t, w, "设置快捷键："+action.Label())
	qualityNode(t, w, ui.RoleDialog, action.Label())
	field := qualityNode(t, w, ui.RoleButton, "录入快捷键")
	if field.Disabled || field.Offscreen || !field.Focusable || !field.Focused {
		t.Fatalf("recorder did not receive focus on open: %+v", field)
	}
}

func checkKeyboardDraft(t *testing.T, w *testWindow, value string, canSave bool) {
	t.Helper()
	field := qualityNode(t, w, ui.RoleButton, "录入快捷键")
	save := qualityNode(t, w, ui.RoleButton, "保存")
	if field.Description != "当前草稿："+value || save.Disabled == canSave || save.Offscreen {
		t.Fatalf("draft=%q save-disabled=%t; want %q save-enabled=%t", field.Description, save.Disabled, value, canSave)
	}
}

func tryDisabledSave(t *testing.T, w *testWindow) {
	t.Helper()
	save := qualityNode(t, w, ui.RoleButton, "保存")
	if !save.Disabled {
		t.Fatal("invalid or unchanged draft still enables Save")
	}
	clickMediaRect(w, save.Bounds) // Exercise the hit target even if it advertises disabled.
	w.Frame()
	qualityNode(t, w, ui.RoleDialog, "")
}

func checkKeyboardClosed(t *testing.T, w *testWindow) {
	t.Helper()
	if d, ok := w.AccessByRole(ui.RoleDialog, ""); ok {
		t.Fatalf("dialog still open: %q", d.Name)
	}
}

func TestKeyboardDialogDismissalDropsDraft(t *testing.T) {
	for _, how := range []string{"cancel", "escape", "backdrop", "window blur", "blur after inside click", "window inactive", "settings tab", "leave settings"} {
		t.Run(how, func(t *testing.T) {
			original := shortcut.Defaults()
			a := &App{Settings: Settings{Shortcuts: original}, OnKeyboardPreferences: func(shortcut.Bindings, bool) error {
				t.Fatal("dismissal must not write preferences")
				return nil
			}}
			w := openKeyboardPage(t, a)
			// This is a real control underneath the scrim; clicking it must only dismiss.
			behind := qualityNode(t, w, ui.RoleButton, "设置快捷键：断开连接").Bounds
			openKeyboardEditor(t, w, shortcut.Fullscreen)
			w.Key(0, ui.KeyF8)
			w.Frame()
			checkKeyboardDraft(t, w, "F8", true)
			switch how {
			case "cancel":
				clickQuality(t, w, "取消")
			case "escape":
				w.Key(0, ui.KeyTab) // Escape must also cancel from a dialog button.
				w.Key(0, ui.KeyEscape)
			case "backdrop":
				clickMediaRect(w, behind)
			case "window blur", "blur after inside click":
				if how == "blur after inside click" {
					p := qualityNode(t, w, ui.RoleDialog, shortcut.Fullscreen.Label()).Bounds
					w.ClickAt(ui.Point{X: p.X + 10, Y: p.Y + 10}) // Top padding is inside the dialog, not its backdrop.
					w.Frame()
					checkKeyboardDraft(t, w, "F8", true)
				}
				w.SetFocused(false)
				w.SetFocused(true)
			case "window inactive":
				w.SetWindowActive(false)
				w.SetWindowActive(true)
			case "settings tab":
				// Real host navigation can change pages without a click on the inert background.
				a.selectSettingsTab(0)
				w.refresh()
				checkKeyboardClosed(t, w)
				clickQuality(t, w, "键盘")
			case "leave settings":
				a.setNav(navDevices)
				w.refresh()
				checkKeyboardClosed(t, w)
				a.ShowSettings()
				w.refresh()
			}
			w.Key(ui.Ctrl, ui.KeyH)
			w.Frame()
			checkKeyboardClosed(t, w)
			openKeyboardEditor(t, w, shortcut.Fullscreen)
			checkKeyboardDraft(t, w, "Ctrl+Alt+F", false)
			if a.Settings.Shortcuts != original {
				t.Fatalf("%s leaked a candidate: %+v", how, a.Settings.Shortcuts)
			}
		})
	}
}

func TestKeyboardDialogNavigationDoesNotCapture(t *testing.T) {
	a := &App{OnKeyboardPreferences: func(shortcut.Bindings, bool) error { t.Fatal("navigation wrote preferences"); return nil }}
	w := openKeyboardPage(t, a)
	openKeyboardEditor(t, w, shortcut.Fullscreen)
	w.Key(0, ui.KeyF6)
	w.Key(0, ui.KeyTab)
	w.Frame()
	if !(w.Focused("保存") || w.Focused("重置") || w.Focused("取消")) {
		t.Fatal("Tab did not move focus from capture to a dialog control")
	}
	w.Key(0, ui.KeyF7) // While on the footer, other keys must not replace the draft.
	w.Key(ui.Shift, ui.KeyTab)
	w.Frame()
	if !w.Focused("录入快捷键") {
		t.Fatal("Shift+Tab did not return focus to the recorder")
	}
	checkKeyboardDraft(t, w, "F6", true)
	w.Key(ui.Shift, ui.KeyBackspace) // Only unmodified Backspace should clear.
	w.Frame()
	checkKeyboardDraft(t, w, "Shift+Backspace", true)
	for _, mods := range []ui.Modifiers{0, ui.Shift} {
		for range 4 { // All four controls are enabled; keyboard focus must wrap inside the modal.
			w.Key(mods, ui.KeyTab)
			w.Frame()
			if !(w.Focused("录入快捷键") || w.Focused("保存") || w.Focused("重置") || w.Focused("取消")) {
				t.Fatal("Tab navigation escaped the modal")
			}
		}
		if !w.Focused("录入快捷键") {
			t.Fatal("capture was not reachable again after cycling controls")
		}
	}
}

func TestKeyboardDialogPhysicalLayoutAndRawKeys(t *testing.T) {
	a := &App{OnKeyboardPreferences: func(shortcut.Bindings, bool) error { t.Fatal("recording wrote preferences"); return nil }}
	w := openKeyboardPage(t, a)
	openKeyboardEditor(t, w, shortcut.Fullscreen)
	// Ctrl on an unmapped layout uses the same position as the session shortcut.
	w.KeyPress(ui.Ctrl, ui.KeyS)
	w.KeyRelease(ui.Ctrl, ui.KeyS)
	w.Frame()
	checkKeyboardDraft(t, w, "Ctrl+S", true)
	// An unmodified unmapped key and raw lock keys must not invent US key names.
	w.ctx.Post(func() {
		a.recordKeyboardDraft(ui.InputEvent{Kind: ui.InputKeyDown, Physical: ui.KeyS})
		Refresh()
	})
	w.Frame()
	tryDisabledSave(t, w)
	clickQuality(t, w, "录入快捷键")
	w.KeyPress(ui.Ctrl, ui.KeyS)
	w.KeyRelease(ui.Ctrl, ui.KeyS)
	w.CodeDown(0, ui.CodeCapsLock)
	w.CodeUp(0, ui.CodeCapsLock)
	w.Frame()
	tryDisabledSave(t, w)
	clickQuality(t, w, "取消")
	checkKeyboardClosed(t, w)
}

func TestKeyboardDialogClearAndResetOneAction(t *testing.T) {
	custom := shortcut.Defaults()
	custom.Fullscreen, custom.Disconnect = "F11", "Alt+K"
	writes := 0
	a := &App{Settings: Settings{Shortcuts: custom}, OnKeyboardPreferences: func(b shortcut.Bindings, echo bool) error {
		writes++
		return b.Validate()
	}}
	w := openKeyboardPage(t, a)
	openKeyboardEditor(t, w, shortcut.Fullscreen)
	w.Key(0, ui.KeyBackspace)
	w.Frame()
	checkKeyboardDraft(t, w, "未设置", true)
	if !w.HasText("请设置快捷键") || a.Settings.Shortcuts != custom || writes != 0 {
		t.Fatal("Backspace persisted the draft or did not display a placeholder")
	}
	clickQuality(t, w, "保存")
	checkKeyboardClosed(t, w)
	cleared := custom
	cleared.Fullscreen = shortcut.Unbound
	n := qualityNode(t, w, ui.RoleButton, "设置快捷键：切换全屏")
	if a.Settings.Shortcuts != cleared || writes != 1 || n.Description != "当前快捷键：未设置" {
		t.Fatalf("clear changed the wrong binding: %+v %q", a.Settings.Shortcuts, n.Description)
	}
	openKeyboardEditor(t, w, shortcut.Fullscreen)
	checkKeyboardDraft(t, w, "未设置", false)
	clickQuality(t, w, "重置")
	checkKeyboardDraft(t, w, "Ctrl+Alt+F", true)
	if writes != 1 || a.Settings.Shortcuts != cleared {
		t.Fatal("per-action reset wrote immediately")
	}
	clickQuality(t, w, "保存")
	checkKeyboardClosed(t, w)
	candidate := custom
	candidate.Fullscreen = shortcut.Defaults().Fullscreen
	if a.Settings.Shortcuts != candidate || writes != 2 {
		t.Fatalf("reset overwrote a different action or did not commit: %+v", a.Settings.Shortcuts)
	}
}

// The preference editor must never mask or resolve an incoming consent request.
func TestKeyboardDraftYieldsToAssistanceConfirmation(t *testing.T) {
	var writes, decisions int
	a := &App{Settings: Settings{Shortcuts: shortcut.Defaults()}}
	a.OnKeyboardPreferences = func(shortcut.Bindings, bool) error { writes++; return nil }
	w := basicSettingsWindow(t, a, 920, 680, 1)
	w.SetFocused(true)
	clickQuality(t, w, "键盘")
	clickQuality(t, w, "设置快捷键：切换全屏")
	if _, open := w.AccessByRole(ui.RoleDialog, "切换全屏"); !open {
		t.Fatal("missing keyboard editor")
	}
	w.Key(0, ui.KeyF11)
	w.Frame()
	r := &AssistanceRequest{Peer: "本地测试", Decide: func(bool) bool { decisions++; return true }}
	a.SetAssistanceStatus(AssistanceStatus{Enabled: true, Request: r})
	w.refresh()
	if _, open := w.AccessByRole(ui.RoleDialog, "切换全屏"); open {
		t.Fatal("editor still above consent")
	}
	if _, open := w.AccessByRole(ui.RoleDialog, "远程协助请求"); !open {
		t.Fatal("pending consent hidden")
	}
	if decisions != 0 || writes != 0 || a.Settings.Shortcuts != shortcut.Defaults() {
		t.Fatalf("transition committed a decision (%d) or a binding (%d)", decisions, writes)
	}
	a.SetAssistanceStatus(AssistanceStatus{})
	w.refresh()
	if _, open := w.AccessByRole(ui.RoleDialog, "切换全屏"); open {
		t.Fatal("discarded draft resurrected")
	}
}
