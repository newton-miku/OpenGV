package desktopui

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// UIA may look up a button before the first frame from the new display and
// invoke it afterwards. The same nodes must survive the pending and committed states.
func TestSessionDisplaySwitchKeepsTitleButtons(t *testing.T) {
	for _, mode := range []string{"control", "watch"} {
		t.Run(mode, func(t *testing.T) {
			s := sampleSession()
			s.ViewOnly = mode == "watch"
			s.NativeVideo, s.FrameWidth, s.FrameHeight = true, 640, 480
			s.Displays = []string{s.DisplayName, "副屏"}
			s.OnSelectDisplay = func(int) { s.DisplayBusy = true }
			s.OnSwitchDisplay = func() {}
			s.Window.Close = func() {}
			w := newTestWindow(t, s.View, 960, 640)
			w.UseScreenReader()
			buttons := func() (ids [3]uint64) {
				t.Helper()
				for _, n := range w.Access().Nodes {
					if n.Role != ui.RoleButton && n.Role != ui.RoleMenuButton {
						continue
					}
					switch n.Label {
					case "连接信息":
						ids[0] = n.ID
					case "控制中心":
						ids[1] = n.ID
					case "关闭":
						ids[2] = n.ID
					}
				}
				for _, id := range ids {
					if id == 0 {
						t.Fatalf("missing title button in %v", ids)
					}
				}
				return ids
			}
			before := buttons()
			if err := w.Click("切换到显示屏 2"); err != nil || !s.DisplayBusy {
				t.Fatalf("switch: %v, busy=%v", err, s.DisplayBusy)
			}
			if got := buttons(); got != before {
				t.Errorf("pending switch replaced title buttons: %v -> %v", before, got)
			}
			info, _ := w.Find("连接信息")
			w.Press(info.Center(), 0)
			s.DisplayIndex, s.DisplayName, s.DisplayBusy = 1, s.Displays[1], false
			s.FrameWidth, s.FrameHeight, s.Stats.Resolution = 800, 600, "800 × 600"
			w.refresh()
			if got := buttons(); got != before {
				t.Errorf("switch acknowledgement replaced title buttons: %v -> %v", before, got)
			}
			w.Release(info.Center())
			if !s.open || !w.HasText(s.Stats.Resolution) {
				t.Fatal("switch interrupted the connection info press or kept the old resolution")
			}
			if err := w.Click("连接信息"); err != nil || s.open {
				t.Fatalf("close info: %v", err)
			}
			if err := w.Click("切换到显示屏 1"); err != nil || !s.DisplayBusy {
				t.Fatalf("switch back: %v", err)
			}
			s.DisplayIndex, s.DisplayName, s.DisplayBusy = 0, s.Displays[0], false
			s.FrameWidth, s.FrameHeight, s.Stats.Resolution = 640, 480, "640 × 480"
			s.PeerName += " updated"
			s.Window.Minimize = func() {}
			w.refresh()
			if got := buttons(); got != before {
				t.Errorf("return switch replaced title buttons: %v -> %v", before, got)
			}
			if err := w.Click("连接信息"); err != nil || !s.open || !w.HasText(s.Stats.Resolution) {
				t.Fatalf("open info after return: %v", err)
			}
			w.Resize(560, 360)
			w.Frame()
			if got := buttons(); got != before {
				t.Errorf("compact layout replaced title buttons: %v -> %v", before, got)
			}
		})
	}
}
