package desktopui

import (
	"github.com/egoist/mygo/ui"
	"testing"
)

// The options menu is a second surface for the same selected session, not
// another opportunity to dial. A watch window never becomes remote control.
func TestDetailOptionsFollowSession(t *testing.T) {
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
			var starts, shows int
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
			// Same label in the preview and options: locate the row by its position
			// relative to Device Information (also inside the popup).
			accountClick(t, w, "设备选项")
			if w.HasText("进入桌面") || !w.HasText(tc.label) {
				t.Fatalf("wrong menu for %s: %v", tc.name, w.Texts())
			}
			info, ok := w.Find("设备信息")
			if !ok {
				t.Fatal("missing popup anchor row")
			}
			w.ClickAt(ui.Point{X: info.X + info.W/2, Y: info.Y + info.H/2 - 34})
			wantStart, wantShow := 0, 0
			if tc.active {
				if tc.live {
					wantShow = 1
				} else {
					wantStart = 1
				}
			}
			if starts != wantStart || shows != wantShow || a.deviceMenuOpen == tc.active {
				t.Fatalf("menu dispatch: starts=%d shows=%d open=%t", starts, shows, a.deviceMenuOpen)
			}
		})
	}
}
