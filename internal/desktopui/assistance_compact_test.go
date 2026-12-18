package desktopui

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// A collapsed receiver must still say which peer is connected and offer an
// independent, scoped Stop; expanding or stopping must not change the page.
func TestCompactAssistanceShowsPeerAndScopedStop(t *testing.T) {
	for _, tc := range []struct {
		name, title, stop          string
		public, byID, watch, files bool
	}{
		{"LAN control", "本机被控中", "断开远控", false, false, false, false},
		{"LAN watch", "本机被观看中", "断开观看", false, false, true, false},
		{"directory watch", "本机被观看中", "断开观看", true, false, true, false},
		{"ID control", "本机被控中", "断开远控", true, true, false, false},
		{"file only", "文件会话进行中", "结束文件会话", true, false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &App{Nav: navSettings}
			n := 0
			s := &AssistanceSession{Peer: "Fixture Desk", Public: tc.public, ByID: tc.byID, WatchOnly: tc.watch, FilesOnly: tc.files, Disconnect: func() { n++ }}
			set := func(session *AssistanceSession) {
				if tc.public {
					a.SetAccountAssistanceStatus(nil, session, time.Second)
				} else {
					a.SetAssistanceStatus(AssistanceStatus{Enabled: true, Session: session, Elapsed: time.Second})
				}
			}
			set(s)
			w := newTestWindow(t, a.View, 920, 680)
			accountClick(t, w, "收起本机协助状态")
			if a.Nav != navSettings || !w.HasText(tc.title) || !w.HasText("对端："+s.Peer) {
				t.Fatal("compact card lost its peer, role or underlying page")
			}
			expand, ok := w.AccessByRole(ui.RoleButton, "展开本机协助状态")
			stop, ok2 := w.AccessByRole(ui.RoleButton, tc.stop)
			if !ok || !ok2 || stop.Disabled || expand.Disabled {
				t.Fatal("compact card needs separate expand and scoped stop buttons")
			}
			e, b := expand.Bounds, stop.Bounds
			if b.W <= 0 || b.H <= 0 || e.W <= 0 || e.H <= 0 || (e.X < b.X+b.W && b.X < e.X+e.W && e.Y < b.Y+b.H && b.Y < e.Y+e.H) {
				t.Fatalf("overlapping or empty hit targets: %+v %+v", e, b)
			}
			accountClick(t, w, tc.stop)
			if n != 1 || a.assistExpanded || !a.outboundBlocked() {
				t.Fatal("stop either expanded, released the role early or missed this session")
			}
			if b, ok := w.AccessByRole(ui.RoleButton, tc.stop); !ok || !b.Disabled {
				t.Fatal("second stop still enabled while closing")
			}
			set(nil)
			w.refresh()
			if a.Nav != navSettings || w.HasText("对端："+s.Peer) || a.outboundBlocked() || (!tc.public && !a.RemoteAssistEnabled) {
				t.Fatal("stop left a peer in the sidebar, lost navigation or switched off the listener")
			}
		})
	}
}
