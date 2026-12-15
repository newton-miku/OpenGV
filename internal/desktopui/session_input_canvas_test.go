package desktopui

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestSessionInputShiftEscapeRepeatAfterRearm(t *testing.T) {
	f := newMouseFixture()
	w := f.w
	f.scene(true)
	// Esc was already held when the canvas acquired the mouse. Shift
	// joins on a repeat, so the named key stays down across both clicks.
	w.KeyDown(ui.KeyEscape)
	w.ClickAt(480, 340)
	w.KeyRepeat(ui.Shift, ui.KeyEscape)
	if f.mouse.captured || f.inputArmed || f.resets != 1 || len(f.events) != 0 {
		t.Fatal("Shift+Esc did not just release capture", f.captures, f.resets, f.events)
	}

	w.ClickAt(480, 340)
	w.Key(ui.Shift, ui.KeyA) // an unrelated key must still pass through
	requireRelativeEvents(t, f.events, ui.InputKeyDown, ui.InputKeyUp)
	f.events = nil
	w.KeyRepeat(ui.Shift, ui.KeyEscape)
	w.KeyRepeat(0, ui.KeyEscape) // Shift came up first
	w.KeyUp(ui.KeyEscape)
	if !f.mouse.captured || !f.inputArmed || f.resets != 1 || len(f.events) != 0 {
		t.Fatal("held Esc released capture again or reached the peer", f.captures, f.resets, f.events)
	}
	w.Key(0, ui.KeyEscape)
	requireRelativeEvents(t, f.events, ui.InputKeyDown, ui.InputKeyUp)
}

func TestSessionInputShiftEscapeRefocus(t *testing.T) {
	for _, release := range []string{"after-refocus", "elsewhere"} {
		t.Run(release, func(t *testing.T) {
			f := newMouseFixture()
			w := f.w
			f.scene(true)
			w.ClickAt(480, 340)
			w.CodeDown(ui.Shift, ui.CodeEscape)
			if f.mouse.captured || f.inputArmed || f.resets != 1 || len(f.events) != 0 {
				t.Fatal("raw Shift+Esc did not just release capture", f.captures, f.resets, f.events)
			}
			w.SetFocused(false)
			w.SetFocused(true)
			if f.inputArmed || f.mouse.captured {
				t.Fatal("focus alone rearmed input")
			}
			w.ClickAt(480, 340)
			if release == "after-refocus" {
				w.CodeUp(0, ui.CodeEscape)
				if len(f.events) != 0 {
					t.Fatal("old Esc release reached the peer", f.events)
				}
			}
			// A fresh press must work even if another window got the release.
			w.CodeDown(0, ui.CodeEscape)
			w.CodeUp(0, ui.CodeEscape)
			requireRelativeEvents(t, f.events, ui.InputKeyDown, ui.InputKeyUp)
		})
	}
}

func TestSessionInputDisabledCanvasAccessibility(t *testing.T) {
	for _, mode := range []string{"watch", "switch"} {
		t.Run(mode, func(t *testing.T) {
			f := newMouseFixture()
			f.ViewOnly, f.DisplayBusy = mode == "watch", mode == "switch"
			f.DisplayNotice = "正在切换显示屏"
			// Both the stats corner and the hidden title query PressedButton.
			f.ShowStats, f.controlBarHidden = f.ViewOnly, f.DisplayBusy
			f.w.Frame()
			if group, ok := f.w.AccessByRole(ui.RoleGroup, "远程画面"); !ok || group.Offscreen || group.Focusable {
				t.Error("disabled canvas must remain a visible, non-focusable group")
			}
			if notice, ok := f.w.AccessByRole(ui.RoleText, f.DisplayNotice); !ok || notice.Offscreen {
				t.Error("display notice missing from the accessibility tree")
			}
		})
	}
}

func TestSessionInputCanvasPressedButtonKeepsNotice(t *testing.T) {
	s := &Session{ViewOnly: true}
	w := ui.NewTester(func(c *ui.Context) {
		// A focusable parent plus PressedButton would infer a leaf button
		// even with a label. Its notice must remain a separate text node.
		canvas := s.inputCanvas(c, ui.Box(c).Fill().Focusable(), nil)
		canvas.PressedButton()
		canvas.Children(func() { ui.Text(c, "切屏提示") })
	}, 320, 180)
	qualityNode(t, w, ui.RoleText, "切屏提示")
}
