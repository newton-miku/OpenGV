package desktopui

import (
	"errors"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestSessionSwitcherOnlyOffersRenderedWindows(t *testing.T) {
	const id = "204958173"
	a := &App{Nav: navSettings}
	v := &a.Account.Desktop
	v.OutgoingID = id
	v.OnShow = func(string) error { t.Fatal("unexpected show"); return nil }
	for _, phase := range []DesktopWindowPhase{DesktopWaiting, DesktopEnded} {
		v.OutgoingPhase = phase
		if rows := a.switcherRows(); len(rows) != 0 {
			t.Fatalf("phase %v listed %d windows", phase, len(rows))
		}
	}
	v.OutgoingPhase = DesktopStreaming
	a.openSessionSwitcher()
	old := a.switcherRows()[0]
	v.OutgoingWatch = true
	a.recallSwitcherRow(old)
	if !a.sessionsOpen || a.sessionsError == "" {
		t.Fatal("stale control row recalled a watch session")
	}
	v.OnShow = func(string) error { return errors.New("window no longer available") }
	a.recallSwitcherRow(a.switcherRows()[0])
	if a.sessionsError != "显示窗口失败：window no longer available" || !a.sessionsOpen {
		t.Fatal("failed activation silently dismissed")
	}
	a.closeSessionSwitcher()
	if a.sessionsError != "" {
		t.Fatal("old error on reopen")
	}
}

func TestSessionSwitcherYieldsToIncoming(t *testing.T) {
	a := &App{Nav: navSettings}
	shows, decisions, stops := 0, 0, 0
	a.LANSessionWindows = func() []LANSessionWindow {
		return []LANSessionWindow{{Address: "fixture:47000", Show: func() error { shows++; return nil }}}
	}
	a.openSessionSwitcher()
	stale := a.switcherRows()[0]
	req := &AssistanceRequest{Peer: "Fixture", Public: true, WatchOnly: true, Decide: func(bool) bool { decisions++; return true }}
	a.SetAccountAssistanceStatus(req, nil, 0)
	a.openSessionSwitcher()
	a.recallSwitcherRow(stale)
	if a.sessionsOpen || !a.assistConsentOpen || shows != 0 || decisions != 0 {
		t.Fatal("switcher displaced or answered a pending request")
	}
	s := &AssistanceSession{Peer: "Fixture", Public: true, WatchOnly: true, Disconnect: func() { stops++ }}
	a.SetAccountAssistanceStatus(nil, s, 0)
	a.assistExpanded = false
	w := ui.NewTester(a.View, 920, 680)
	accountClick(t, w, "会话窗口")
	if a.sessionsOpen || !w.HasText("本机被观看中") || stops != 0 || len(a.switcherRows()) != 0 {
		t.Fatal("title bar did not return to local session status")
	}
	accountClick(t, w, "断开观看")
	if stops != 1 || shows != 0 || decisions != 0 {
		t.Fatalf("unexpected actions: stop=%d show=%d consent=%d", stops, shows, decisions)
	}
}

// A title-bar switcher is for windows that already exist. It must work from
// another page, without reselecting a device or requesting new access.
func TestSessionSwitcherRecallsExistingWindow(t *testing.T) {
	for _, watch := range []bool{false, true} {
		const id = "204958173"
		a := &App{Nav: navSettings}
		a.Account.Configured = true
		a.Account.SetDirectory("test", []AccountDevice{{ID: id, Name: "Studio", Online: true}})
		v := &a.Account.Desktop
		v.OutgoingID, v.OutgoingWatch, v.OutgoingPhase = id, watch, DesktopStreaming
		shows := 0
		v.OnShow = func(got string) error {
			if got != id {
				t.Fatalf("wrong session %s", got)
			}
			shows++
			return nil
		}
		v.OnConnect = func(string) { t.Fatal("new control invitation") }
		v.OnWatch = func(string) { t.Fatal("new view invitation") }
		w := ui.NewTester(a.View, 920, 680)
		accountClick(t, w, "会话窗口")
		if !w.HasText("当前会话") {
			t.Fatal("title bar did not open the current sessions panel")
		}
		label := "显示远控窗口"
		if watch {
			label = "显示观看窗口"
		}
		accountClick(t, w, label)
		if shows != 1 || a.Nav != navSettings || w.HasText("当前会话") {
			t.Fatalf("wanted one recall, same page, panel dismissed: shows=%d nav=%d", shows, a.Nav)
		}
	}
}
