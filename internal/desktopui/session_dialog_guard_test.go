package desktopui

import (
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"opengv/internal/power"
)

// Check a queued callback independently of repaint, and also revoke access
// between pointer down and up on the visible button.
func TestSessionDialogRevocation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		revoke func(*Session)
	}{
		{"view-only", func(s *Session) { s.ViewOnly = true }},
		{"ended", func(s *Session) { s.Ended = true }},
		{"channel", func(s *Session) { s.OnShutdownDevice, s.OnKeymap = nil, nil }},
	} {
		t.Run("menu/"+tc.name, func(t *testing.T) {
			s, _, _ := powerFixture()
			s.OnKeymap = func([]string) error { return nil }
			w := newTestWindow(t, s.View, 960, 640)
			if err := w.Click("控制中心"); err != nil {
				t.Fatal(err)
			}
			tc.revoke(s)
			w.refresh()
			for _, path := range [][]string{{"电源", "关闭被控端"}, {"外设", "按键映射…"}} {
				if err := w.chooseMenuItem(path...); err == nil || !strings.Contains(err.Error(), "disabled") {
					t.Fatalf("expected disabled %q after revocation, got %v", path, err)
				}
			}
		})
		for _, event := range []string{"dispatch", "repaint", "release"} {
			revoke := func(t *testing.T, s *Session, button string, dispatch func()) {
				t.Helper()
				w := newTestWindow(t, s.View, 960, 640)
				r, ok := w.Find(button)
				if !ok {
					t.Fatalf("missing dialog button %q", button)
				}
				x, y := r.X+r.W/2, r.Y+r.H/2
				if event == "release" {
					w.Press(ui.Point{X: x, Y: y}, 0)
				}
				tc.revoke(s)
				switch event {
				case "dispatch":
					dispatch()
					return // Do not let a repaint clean up for the handler.
				case "repaint":
					w.refresh()
				case "release":
					w.Release(ui.Point{X: x, Y: y})
				}
				if w.HasText(button) {
					t.Fatalf("revoked button %q is still visible", button)
				}
			}
			t.Run("power/"+tc.name+"/"+event, func(t *testing.T) {
				s, restarts, shutdowns := powerFixture()
				s.askPower(power.Shutdown)
				revoke(t, s, "确认关机", func() { s.confirmPower(power.Shutdown) })
				if *restarts != 0 || *shutdowns != 0 || s.powerOpen || s.powerAction != 0 {
					t.Fatalf("requests = %d/%d, open = %v, pending = %v", *restarts, *shutdowns, s.powerOpen, s.powerAction)
				}
				s.askPower(power.Shutdown)
				if s.powerOpen {
					t.Fatal("reopened confirmation without permission")
				}
			})
			t.Run("keymap/"+tc.name+"/"+event, func(t *testing.T) {
				s, applied, _ := keymapSession()
				live := slices.Clone(s.KeymapRules)
				s.askKeymap()
				s.keymapDraft, s.keymapError = []string{"Q=LeftCtrl"}, "previous error"
				revoke(t, s, "应用", s.applyKeymap)
				if *applied != nil || !slices.Equal(s.KeymapRules, live) {
					t.Fatalf("applied = %q, live = %q", *applied, s.KeymapRules)
				}
				if s.keymapOpen || s.keymapDraft != nil || s.keymapError != "" {
					t.Fatalf("open = %v, draft = %q, error = %q", s.keymapOpen, s.keymapDraft, s.keymapError)
				}
			})
		}
	}
}

func TestPowerConfirmationRequiresMatchingPendingAction(t *testing.T) {
	s, restarts, shutdowns := powerFixture()
	s.askPower(power.Action(99))
	if s.powerOpen {
		t.Fatal("unknown action opened a confirmation")
	}
	s.askPower(power.Restart)
	s.confirmPower(power.Shutdown)
	if *restarts != 0 || *shutdowns != 0 || !s.powerOpen || s.powerAction != power.Restart {
		t.Fatal("unrelated confirmation executed or replaced the pending restart")
	}
	s.confirmPower(power.Restart)
	s.confirmPower(power.Restart)
	if *restarts != 1 || *shutdowns != 0 {
		t.Fatalf("requests = %d/%d after duplicate confirmation", *restarts, *shutdowns)
	}
}

func TestPowerPressCannotConfirmReplacement(t *testing.T) {
	s, restarts, shutdowns := powerFixture()
	s.askPower(power.Shutdown)
	w := newTestWindow(t, s.View, 960, 640)
	r, ok := w.Find("确认关机")
	if !ok {
		t.Fatal("missing shutdown confirmation")
	}
	x, y := r.X+r.W/2, r.Y+r.H/2
	w.Press(ui.Point{X: x, Y: y}, 0)
	s.OnShutdownDevice = nil
	s.askPower(power.Restart)
	w.Release(ui.Point{X: x, Y: y})
	if *restarts != 0 || *shutdowns != 0 || !w.HasText("确认重启") {
		t.Fatal("a press on the revoked action consumed the new confirmation")
	}
	if err := w.Click("确认重启"); err != nil {
		t.Fatal(err)
	}
	if *restarts != 1 || *shutdowns != 0 {
		t.Fatalf("requests = %d/%d after explicit restart confirmation", *restarts, *shutdowns)
	}
}

func TestKeymapDismissDiscardsPendingApply(t *testing.T) {
	s, _, _ := keymapSession()
	s.OnKeymap = func([]string) error {
		t.Fatal("applied a dismissed draft")
		return nil
	}
	w := newTestWindow(t, s.View, 960, 640)
	if err := w.Click("控制中心"); err != nil {
		t.Fatal(err)
	}
	if err := w.chooseMenuItem("外设", "按键映射…"); err != nil {
		t.Fatal(err)
	}
	if !s.keymapOpen || !w.HasText("应用") {
		t.Fatal("menu did not open the keymap panel")
	}
	s.keymapError = "previous error"
	w.Key(0, ui.KeyEscape)
	if s.keymapOpen || s.keymapDraft != nil || s.keymapError != "" {
		t.Fatal("Escape left the draft or error behind")
	}
	s.applyKeymap()
}

func TestSessionOptionsDismissal(t *testing.T) {
	for _, dismissal := range []string{"escape", "backdrop"} {
		t.Run(dismissal, func(t *testing.T) {
			s := fixtureQualitySession()
			s.OnQualitySettings = func(int32, int32, uint32) { t.Fatal("dismissed draft sent to host") }
			var events []ui.InputEvent
			w := shortcutInputWindow(t, s, &events)
			w.ClickAt(ui.Point{X: 480, Y: 300})
			clickSessionOptions(t, w)
			clickQuality(t, w, "高级设置")
			typeQuality(t, w, "24.2")
			s.DisplayBusy = true
			s.applyOptionsPanel()
			if !s.qualityOpen {
				t.Fatal("applied to an unconfirmed display")
			}
			s.DisplayBusy = false
			w.refresh()
			if dismissal == "escape" {
				w.Key(0, ui.KeyEscape)
			} else {
				w.ClickAt(ui.Point{X: 65, Y: 190})
			}
			w.Frame()
			if s.qualityOpen || s.inputArmed || len(events) != 0 {
				t.Fatalf("dialog not dismissed locally: open=%t armed=%t events=%v", s.qualityOpen, s.inputArmed, events)
			}
			s.applyOptionsPanel()
			clickSessionOptions(t, w)
			if s.qualityMbps == "24.2" || w.HasText("收起高级设置") {
				t.Fatal("restored cancelled draft or disclosure")
			}
		})
	}
}
