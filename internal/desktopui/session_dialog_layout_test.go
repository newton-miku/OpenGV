package desktopui

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"opengv/internal/power"
)

// Access reports clipped bounds: a button can still be clickable at its
// center while part of its 60x36 minimum target is outside the panel.
func checkSessionDialogButtons(t *testing.T, w *testWindow, labels ...string) {
	t.Helper()
	dialog, ok := w.AccessByRole(ui.RoleDialog, "")
	if !ok {
		t.Fatal("missing session dialog")
	}
	panel := dialog.Bounds
	right := panel.X
	for _, label := range labels {
		b, ok := w.AccessByRole(ui.RoleButton, label)
		r := b.Bounds
		if !ok || b.Disabled || r.W < 60 || r.H < 36 || r.X < right || r.X+r.W > panel.X+panel.W ||
			r.Y < panel.Y || r.Y+r.H > panel.Y+panel.H {
			t.Fatalf("%q missing, disabled, overlapping or clipped: %+v in %+v", label, r, panel)
		}
		right = r.X + r.W
	}
}

func TestSessionDialogLayout(t *testing.T) {
	peer := strings.Repeat("远程工作站-Studio-", 20) + "A01"
	for _, size := range [][2]int{{448, 256}, {480, 300}, {640, 360}, {960, 640}} {
		width, height := size[0], size[1]
		name := fmt.Sprintf("%dx%d", width, height)
		t.Run(name+"/power", func(t *testing.T) {
			s, restarts, shutdowns := powerFixture()
			s.PeerName = peer
			s.askPower(power.Restart)
			w := newTestWindow(t, s.View, width, height)
			if n, ok := w.AccessNamed(power.AbortHint); !ok || n.Offscreen || n.Bounds.H < 12 {
				t.Fatalf("long device name hid the cancellation hint: %+v", n.Bounds)
			}
			checkSessionDialogButtons(t, w, "取消", "确认重启")
			if err := w.Click("取消"); err != nil || s.powerOpen || *restarts != 0 || *shutdowns != 0 {
				t.Fatalf("cancel: %v, open=%v requests=%d/%d", err, s.powerOpen, *restarts, *shutdowns)
			}
			s.askPower(power.Shutdown)
			w.SetScale(1.25)
			w.refresh()
			w.Scroll(ui.Point{X: float32(width) / 2, Y: float32(height) / 2}, 0, 1000)
			checkSessionDialogButtons(t, w, "取消", "确认关机")
			if err := w.Click("确认关机"); err != nil || s.powerOpen || *restarts != 0 || *shutdowns != 1 {
				t.Fatalf("confirm: %v, open=%v requests=%d/%d", err, s.powerOpen, *restarts, *shutdowns)
			}
		})
		t.Run(name+"/keymap", func(t *testing.T) {
			s, applied, applyErr := keymapSession()
			s.PeerName = peer
			for _, key := range "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789" {
				s.KeymapRules = append(s.KeymapRules, string(key)+"=LeftCtrl")
			}
			live := slices.Clone(s.KeymapRules)
			reason := strings.Repeat("不认识的目标按键「MissingKey」。", 32)
			*applyErr = errors.New(reason)
			s.askKeymap()
			w := newTestWindow(t, s.View, width, height)
			checkSessionDialogButtons(t, w, "清空", "取消", "应用")
			reject := func() {
				t.Helper()
				if err := w.Click("应用"); err != nil || !s.keymapOpen || *applied != nil {
					t.Fatalf("rejected apply: %v, open=%v applied=%v", err, s.keymapOpen, *applied)
				}
				checkSessionDialogButtons(t, w, "清空", "取消", "应用")
				if n, ok := w.AccessNamed(reason); !ok || n.Offscreen || n.Bounds.H < 12 {
					t.Fatalf("rejection not visible after apply: %+v", n.Bounds)
				}
			}
			reject()
			w.Scroll(ui.Point{X: float32(width) / 2, Y: float32(height) / 2}, 0, -10000)
			if n, ok := w.AccessNamed(reason); ok && !n.Offscreen && n.Bounds.H > 0 {
				t.Fatalf("error prevented scrolling back to presets: %+v", n.Bounds)
			}
			reject()
			if err := w.Click("清空"); err != nil || len(s.keymapDraft) != 0 || s.keymapError != "" {
				t.Fatalf("clear: %v, draft=%v error=%q", err, s.keymapDraft, s.keymapError)
			}
			checkSessionDialogButtons(t, w, "清空", "取消", "应用")
			if err := w.Click("取消"); err != nil || s.keymapOpen || *applied != nil || !slices.Equal(live, s.KeymapRules) {
				t.Fatalf("cancel changed live rules or failed: %v", err)
			}
			*applyErr = nil
			s.askKeymap()
			w.SetScale(1.25)
			w.refresh()
			w.Scroll(ui.Point{X: float32(width) / 2, Y: float32(height) / 2}, 0, 10000)
			if n, ok := w.AccessNamed(keymapDraftText(live)); !ok || n.Offscreen || n.Bounds.H < 12 {
				t.Fatalf("cannot scroll to current mappings: %+v", n.Bounds)
			}
			checkSessionDialogButtons(t, w, "清空", "取消", "应用")
			if err := w.Click("应用"); err != nil || s.keymapOpen || !slices.Equal(live, *applied) {
				t.Fatalf("apply after scrolling: %v, open=%v applied=%v", err, s.keymapOpen, *applied)
			}
		})
	}
}
