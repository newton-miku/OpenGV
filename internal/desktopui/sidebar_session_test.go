package desktopui

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestSignedInSidebarLeadsWithMyDevices(t *testing.T) {
	a := &App{}
	a.Account.Configured = true
	a.Account.SetDirectory("alice", []AccountDevice{{ID: "204958173", Name: "Fixture local device", Online: true, Current: true}})
	w := ui.NewTester(a.sidebar, 240, 680)
	mine, ok := w.Find("我的设备")
	lan, found := w.Find("局域网设备")
	if !ok || !found || mine.Y >= lan.Y || !w.HasText("暂无其他设备") || w.HasText("Fixture local device") {
		t.Fatalf("signed-in self-only groups: My Devices y=%v, LAN y=%v", mine.Y, lan.Y)
	}
	a.Account.SetDirectory("", nil)
	w.Frame()
	if w.HasText("我的设备") || w.HasText("暂无其他设备") || !w.HasText("局域网设备") {
		t.Fatal("signed-out sidebar still shows the account group")
	}
}

func TestSidebarBadgeFollowsRenderedPeer(t *testing.T) {
	const id = "204958173"
	const other = "716307182"
	for _, tc := range []struct {
		name, target        string
		phase               DesktopWindowPhase
		watch, online, want bool
	}{
		{"online only", "", DesktopWaiting, false, true, false}, {"no frame", id, DesktopWaiting, false, true, false}, {"rendered control", id, DesktopStreaming, false, true, true},
		{"directory lags first frame", id, DesktopStreaming, false, false, true}, {"rendered watch", id, DesktopStreaming, true, true, true}, {"waiting watch", id, DesktopWaiting, true, true, false},
		{"ended", id, DesktopEnded, false, true, false}, {"unknown target", "933188405", DesktopStreaming, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &App{}
			a.Account.Configured = true
			a.Account.SetDirectory("alice", []AccountDevice{{ID: other, Name: "Another", Online: true}, {ID: id, Name: "Target", Online: tc.online}})
			a.SelectAccountDevice(other)
			v := &a.Account.Desktop
			v.OutgoingID, v.OutgoingPhase, v.OutgoingWatch = tc.target, tc.phase, tc.watch
			w := ui.NewTester(a.sidebar, 240, 680)
			badge, ok := w.Find("1")
			if ok != tc.want {
				t.Fatalf("rendered badge=%t, want %t for %s", ok, tc.want, tc.name)
			}
			if ok {
				row, found := w.Find("Target")
				if !found || badge.Y+badge.H/2 < row.Y || badge.Y+badge.H/2 > row.Y+row.H {
					t.Fatalf("badge on wrong row: target=%v badge=%v", row, badge)
				}
			}
		})
	}
}
