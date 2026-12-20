package desktopui

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// Directory management must not turn into a session action. The primary
// preview remains the only control/show button, even for a watched device.
func TestDetailOptionsAndSessionCard(t *testing.T) {
	const id = "204958173"
	for _, tc := range []struct {
		name                string
		phase               DesktopWindowPhase
		live, watch, online bool
		label               string
		active              bool
	}{
		{"idle", DesktopWaiting, false, false, true, "远程控制", true},
		{"offline", DesktopWaiting, false, false, false, "远程控制", false},
		{"waiting", DesktopWaiting, true, false, true, "等待远端画面…", false},
		{"streaming", DesktopStreaming, true, false, false, "显示远控窗口", true},
		{"ended", DesktopEnded, true, false, true, "会话已结束", false},
		{"watch waiting", DesktopWaiting, true, true, true, "等待观看画面…", false},
		{"watch rendered", DesktopStreaming, true, true, true, "显示观看窗口", true},
		{"watch ended", DesktopEnded, true, true, true, "会话已结束", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &App{}
			a.Account.Configured = true
			a.Account.SetDirectory("alice", []AccountDevice{{ID: id, Name: "Selected", Online: tc.online, ViewAvailable: true}})
			if !a.SelectAccountDevice(id) {
				t.Fatal("missing target")
			}
			v := &a.Account.Desktop
			if tc.live {
				v.OutgoingID = id
				v.OutgoingPhase = tc.phase
				v.OutgoingWatch = tc.watch
			}
			var starts, shows, refreshes int
			a.Account.OnRefresh = func() { refreshes++ }
			a.Account.OnRemove = func(string) { t.Fatal("refresh removed device") }
			v.OnConnect = func(got string) {
				if got != id {
					t.Fatalf("wrong start target %s", got)
				}
				starts++
			}
			v.OnShow = func(got string) error {
				if got != id {
					t.Fatalf("wrong window %s", got)
				}
				shows++
				return nil
			}
			a.OnConnect = func(string, string) error { t.Fatal("directory action called LAN"); return nil }
			w := newTestWindow(t, a.View, 920, 680)
			accountClick(t, w, "设备选项")
			if w.HasText("进入桌面") || !w.HasText(tc.label) {
				t.Fatalf("wrong menu for %s: %v", tc.name, w.Texts())
			}
			actions := a.accountDeviceMenu(a.Account.Devices[0])
			if len(actions) != 3 || actions[0].label != "刷新" || actions[1].label != "设备信息" || actions[2].label != "删除设备" {
				t.Fatalf("unexpected directory menu: %+v", actions)
			}
			var lastY float32
			for _, item := range actions {
				b, ok := w.AccessByRole(ui.RoleButton, item.label)
				if !ok || b.Disabled || b.Offscreen || b.Bounds.Y <= lastY {
					t.Fatalf("missing or misplaced %q: %+v", item.label, b)
				}
				lastY = b.Bounds.Y
			}
			accountClick(t, w, "刷新")
			if starts != 0 || shows != 0 || refreshes != 1 || a.deviceMenuOpen {
				t.Fatalf("menu dispatch: starts=%d shows=%d refresh=%d open=%t", starts, shows, refreshes, a.deviceMenuOpen)
			}
			card, ok := w.AccessByRole(ui.RoleButton, tc.label)
			if !ok || card.Disabled == tc.active {
				t.Fatalf("unexpected session card: %+v", card)
			}
			w.ClickAt(card.Bounds.Center())
			wantStart, wantShow := 0, 0
			if tc.active {
				if tc.live {
					wantShow = 1
				} else {
					wantStart = 1
				}
			}
			if starts != wantStart || shows != wantShow {
				t.Fatalf("card dispatch: starts=%d shows=%d", starts, shows)
			}
		})
	}
}
