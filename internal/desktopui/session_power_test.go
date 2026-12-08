package desktopui

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"opengv/internal/power"
)

func powerFixture() (*Session, *int, *int) {
	s := sampleSession()
	var restarts, shutdowns int
	s.OnRestartDevice = func() { restarts++ }
	s.OnShutdownDevice = func() { shutdowns++ }
	return s, &restarts, &shutdowns
}

// The menu entry must not reach the wire: this action ends the session, so a
// single misclick may never restart or shut a machine down.
func TestPowerMenuOnlyOpensConfirmation(t *testing.T) {
	s, restarts, shutdowns := powerFixture()
	w := ui.NewTester(s.View, 960, 640)
	if err := w.Click("控制中心"); err != nil {
		t.Fatalf("open control center: %v", err)
	}
	w.Frame()
	if err := w.ChooseMenuItem("电源", "关闭被控端"); err != nil {
		t.Fatalf("click power entry: %v", err)
	}
	if *restarts != 0 || *shutdowns != 0 {
		t.Fatalf("power request fired without confirmation: %d/%d", *restarts, *shutdowns)
	}
	if !s.powerOpen || s.powerAction != power.Shutdown {
		t.Fatalf("pending action = %v, open = %v", s.powerAction, s.powerOpen)
	}
	for _, want := range []string{"确认关机", "取消"} {
		if !w.HasText(want) {
			t.Fatalf("confirmation dialog missing %q, got %q", want, w.Texts())
		}
	}
}

func TestPowerConfirmDeliversExactlyOnce(t *testing.T) {
	s, _, shutdowns := powerFixture()
	s.askPower(power.Shutdown)
	w := ui.NewTester(s.View, 960, 640)
	if err := w.Click("确认关机"); err != nil {
		t.Fatalf("confirm: %v", err)
	}
	if *shutdowns != 1 {
		t.Fatalf("shutdown requests = %d, want 1", *shutdowns)
	}
	if s.powerOpen || s.powerAction != 0 {
		t.Fatalf("dialog survived confirmation: open = %v, action = %v", s.powerOpen, s.powerAction)
	}
}

func TestPowerDialogCancelSendsNothing(t *testing.T) {
	s, restarts, shutdowns := powerFixture()
	s.askPower(power.Restart)
	w := ui.NewTester(s.View, 960, 640)
	if err := w.Click("取消"); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if *restarts != 0 || *shutdowns != 0 {
		t.Fatalf("cancel sent a request: %d/%d", *restarts, *shutdowns)
	}
	if s.powerOpen || s.powerAction != 0 {
		// A stale action would let the next repaint confirm a request the user
		// already declined.
		t.Fatalf("cancel left state behind: open = %v, action = %v", s.powerOpen, s.powerAction)
	}
}

// The status line comes from the peer, so the panel must clear its own state
// before the callback runs; otherwise a repaint inside the callback could show
// the dialog for a request that already left.
func TestConfirmPowerClearsStateBeforeCallback(t *testing.T) {
	s, _, _ := powerFixture()
	var sawOpen bool
	var sawAction power.Action
	s.OnShutdownDevice = func() {
		sawOpen = s.powerOpen
		sawAction = s.powerAction
	}
	s.askPower(power.Shutdown)
	s.confirmPower(power.Shutdown)
	if sawOpen || sawAction != 0 {
		t.Fatalf("callback saw open=%v action=%v", sawOpen, sawAction)
	}
}

func TestPowerBlockedExplainsWhy(t *testing.T) {
	run := func() {}
	for _, tc := range []struct {
		name  string
		build func() *Session
		want  string
	}{
		{name: "ended", build: func() *Session { s, _, _ := powerFixture(); s.Ended = true; return s }, want: "会话已结束"},
		{name: "watch-only", build: func() *Session { s, _, _ := powerFixture(); s.ViewOnly = true; return s }, want: "仅观看的会话不能操作被控端电源"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			blocked, reason := tc.build().powerBlocked(run)
			if !blocked || reason != tc.want {
				t.Fatalf("blocked = %v, reason = %q, want %q", blocked, reason, tc.want)
			}
		})
	}
	if blocked, reason := (&Session{}).powerBlocked(nil); !blocked || reason != "当前控制端没有电源通道" {
		t.Fatalf("missing channel = %v, %q", blocked, reason)
	}
	if blocked, _ := (&Session{}).powerBlocked(run); blocked {
		t.Fatal("a live channel must not be blocked")
	}
}

// Ask must refuse when no channel can carry the request: opening a dialog whose
// confirm button cannot deliver anything is a lie.
func TestAskPowerNeedsChannel(t *testing.T) {
	s := sampleSession()
	s.askPower(power.Restart)
	if s.powerOpen || s.powerAction != 0 {
		t.Fatalf("opened without a channel: open = %v", s.powerOpen)
	}
	s.OnRestartDevice = func() {}
	s.Ended = true
	s.askPower(power.Restart)
	if s.powerOpen {
		t.Fatal("opened on an ended session")
	}
}
