package desktopui

import (
	"errors"
	"github.com/egoist/mygo/ui"
	"testing"
)

func TestAccountViewDetailRoutes(t *testing.T) {
	const id = "204958173"
	const other = "827413659"
	rows := []AccountDevice{{ID: id, Name: "Watch target", Online: true, ViewAvailable: true}, {ID: other, Name: "Other", Online: true, ViewAvailable: true}}
	a := &App{}
	a.Account.Configured = true
	a.Account.SetDirectory("alice", rows)
	if !a.SelectAccountDevice(id) {
		t.Fatal("select directory target")
	}
	v := &a.Account.Desktop
	var requests, recalls, stops int
	v.OnWatch = func(got string) {
		if got != id {
			t.Fatalf("wrong target %q", got)
		}
		requests++
	}
	v.OnConnect = func(string) { t.Fatal("watch invoked remote control") }
	a.OnWatch = func(string, string) error { t.Fatal("account watch invoked LAN"); return nil }
	w := ui.NewTester(a.View, 920, 680)
	accountClick(t, w, "观看模式")
	if requests != 1 {
		t.Fatalf("toolbar issued %d requests", requests)
	}
	old, why := a.availableDeviceTool(toolWatch)
	if old.run == nil || why != "" {
		t.Fatalf("start unavailable: %q", why)
	}
	a.SelectAccountDevice(other)
	old.run()
	a.SelectAccountDevice(id)
	v.OutgoingID, v.OutgoingWatch, v.OutgoingPhase = id, true, DesktopWaiting
	var showErr = errors.New("window unavailable")
	v.OnShow = func(got string) error {
		if got != id {
			t.Fatalf("recall target %q", got)
		}
		recalls++
		return showErr
	}
	v.OnCancel = func() { stops++ }
	old.run()
	if it, _ := a.availableDeviceTool(toolWatch); it.run != nil {
		t.Fatal("recall before first frame")
	}
	v.OutgoingPhase = DesktopStreaming
	w = ui.NewTester(a.View, 920, 680)
	if !w.HasText("观看中") || w.HasText("被控中") {
		t.Fatal("watch stream is not visibly distinguished from control")
	}
	accountClick(t, w, "显示观看窗口")
	if recalls != 1 || requests != 1 || !w.HasText("显示观看窗口失败："+showErr.Error()) {
		t.Fatalf("recall/new request counts %d/%d or missing visible error", recalls, requests)
	}
	showErr = nil
	accountClick(t, w, "显示观看窗口")
	accountClick(t, w, "结束观看")
	if recalls != 2 || requests != 1 || stops != 1 || v.ShowError != "" {
		t.Fatalf("recalls=%d requests=%d stops=%d error=%q", recalls, requests, stops, v.ShowError)
	}
	show, _ := a.availableDeviceTool(toolWatch)
	v.OutgoingID, v.OutgoingWatch, v.OutgoingPhase = "", false, DesktopWaiting
	show.run() // a stale recall must not start a second request
	rows[0].ViewAvailable = false
	a.Account.SetDirectory("alice", rows)
	old.run() // expired receiver capability
	if it, why := a.availableDeviceTool(toolWatch); it.run != nil || why == "" {
		t.Fatalf("missing unavailable reason: %q", why)
	}
	if recalls != 2 || requests != 1 {
		t.Fatalf("stale invocation: recall=%d request=%d", recalls, requests)
	}
}
