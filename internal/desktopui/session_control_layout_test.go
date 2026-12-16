package desktopui

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"

	"opengv/internal/shortcut"
)

// Tester returns clipped rectangles. A clipped sliver or zero-sized row
// is not a usable target even if its coordinates are within the client.
func checkControlRow(t *testing.T, label string, r ui.Rect, width, height int) {
	t.Helper()
	if r.W < 120 || r.H < 20 || r.X < 4 || r.X+r.W > float32(width)-4 || r.Y < 4 || r.Y+r.H > float32(height)-4 {
		t.Fatalf("%dx%d: %s missing or clipped: %+v", width, height, label, r)
	}
}

// ChooseMenuItem bypasses layout and hit testing. Exercise the actual rows,
// including the menu entry that shares its name with the full-screen title button.
func TestSessionControlCenterSmallViewport(t *testing.T) {
	for _, tc := range []struct {
		width, height int
		scale         float32
		watch         bool
	}{
		{784, 462, 1.25, false},
		{768, 432, 1.5, false},
		{640, 360, 2, false},
		{568, 320, 1.25, true},
		{512, 288, 1.5, false},
		{320, 240, 1, true},
	} {
		t.Run(fmt.Sprintf("%dx%d", tc.width, tc.height), func(t *testing.T) {
			s := sampleSession()
			s.ViewOnly = tc.watch
			s.Displays = []string{s.DisplayName, "副屏"}
			s.OnSelectDisplay = func(int) {}
			s.OnSwitchDisplay = func() {}
			s.OnAppWindows = func() {}
			full, exits := false, 0
			s.IsFullscreen = func() bool { return full }
			s.OnFullscreen = func() { full = !full }
			s.OnDisconnect = func() { exits++ }
			w := ui.NewTester(s.View, tc.width, tc.height)
			w.SetScale(tc.scale)
			w.SetWindowActive(true)
			// With two display tabs and the app picker, the full-width
			// trigger used to cover the signal button at 512 DIPs.
			if err := w.Click("连接信息"); err != nil || !s.open {
				t.Fatal("connection button", err)
			}
			w.Key(0, ui.KeyEscape)
			exit := "退出远控"
			if tc.watch {
				exit = "退出观看"
			}
			for _, action := range []string{"全屏", "退出全屏", exit} {
				if full {
					w.Move(float32(tc.width)/2, 1)
					w.Advance(titleDwell)
				}
				if err := w.Click("控制中心"); err != nil {
					t.Fatal(err)
				}
				info, ok := w.AccessByRole(ui.RoleMenuItem, action)
				r := info.Bounds
				if !ok || r.Y < SessionTitleBarHeight {
					t.Fatalf("missing %s menu row: %+v", action, r)
				}
				checkControlRow(t, action, r, tc.width, tc.height)
				w.ClickAt(r.X+r.W/2, r.Y+r.H/2)
				if s.menuOpen || full != (action == "全屏") {
					t.Fatalf("%s: menu=%v full=%v exits=%d", action, s.menuOpen, full, exits)
				}
			}
			if exits != 1 {
				t.Fatalf("%s ran %d times", exit, exits)
			}
		})
	}
}

func TestSessionControlCenterSubmenuBounds(t *testing.T) {
	s := fixtureQualitySession()
	s.OnAutomaticQuality = func(string) bool { return true }
	s.QualityNotice = "合成提示"
	s.HostMaxFPS = 240
	var fps int32
	s.OnQualitySettings = func(_, f int32, _ uint32) { fps = f }
	w := ui.NewTester(s.View, 960, 640)
	w.SetScale(1.25)
	for _, size := range [][2]int{{784, 462}, {640, 360}, {568, 320}, {512, 288}, {480, 360}, {400, 320}, {280, 240}} {
		if err := w.Click("控制中心"); err != nil {
			t.Fatal(err)
		}
		// Resize with the menu open, then traverse two levels by pointer.
		w.SetSize(size[0], size[1])
		w.Frame()
		for _, label := range []string{"画质", "当前画质", "查看实时画质", "帧率", "240 fps"} {
			r, _ := w.Find(label)
			checkControlRow(t, label, r, size[0], size[1])
			if label == "画质" || label == "帧率" {
				w.Move(r.X+r.W/2, r.Y+r.H/2)
			} else if label == "当前画质" && size[1] == 240 {
				// The entire quality list cannot fit here; scroll to its last row.
				w.Scroll(r.X+r.W/2, r.Y+r.H/2, 0, 1000)
			}
		}
		fps = 0
		if err := w.Click("240 fps"); err != nil || fps != 240 {
			t.Fatalf("%v: fps=%d: %v", size, fps, err)
		}
	}
}

func TestSessionControlCenterShortScroll(t *testing.T) {
	s := sampleSession()
	s.Displays = []string{s.DisplayName, "副屏"}
	s.OnSelectDisplay = func(int) {}
	s.OnSwitchDisplay = func() {}
	exits := 0
	s.OnDisconnect = func() { exits++ }
	s.Shortcuts = shortcut.Defaults()
	s.Shortcuts.Disconnect = "Ctrl+Shift+Alt+Backspace"
	w := ui.NewTester(s.View, 320, 240)
	if err := w.Click("控制中心"); err != nil {
		t.Fatal(err)
	}
	if w.HasText("Backspace") {
		t.Fatal("long shortcut crowded out the disconnect label")
	}
	r, _ := w.Find("退出远控")
	checkControlRow(t, "退出远控", r, 320, 240)
	w.Scroll(r.X+r.W/2, r.Y+r.H/2, 0, 1000)
	tool, _ := w.Find("工具")
	checkControlRow(t, "工具", tool, 320, 240)
	// On a very narrow title bar, connection details must still be
	// reachable from the control center without using the signal button.
	security, _ := w.Find("安全")
	w.Move(security.X+security.W/2, security.Y+security.H/2)
	if err := w.Click("查看连接信息"); err != nil || !s.open || !w.HasText("设备 ID") {
		t.Fatal("connection info", err)
	}
	w.Key(0, ui.KeyEscape)
	// The hint was elided, not the binding.
	w.Key(ui.Ctrl|ui.Shift|ui.Alt, ui.KeyBackspace)
	if exits != 1 {
		t.Fatalf("disconnect shortcut ran %d times", exits)
	}
}

func TestSessionCompactTitleHitTargets(t *testing.T) {
	for _, watch := range []bool{false, true} {
		s := sampleSession()
		s.PeerName = "一个非常长的电脑名称 - studio"
		s.ViewOnly = watch
		s.Displays = []string{s.DisplayName, "副屏", "投影仪"}
		selected, opened := -1, 0
		s.OnSelectDisplay = func(i int) { selected = i }
		s.OnAppWindows = func() { opened++ }
		s.Stats.Duration = "100:58:59"
		s.Stats.PresentFPS = "144.0 fps"
		s.Stats.Bitrate = "74.7 Mbps"
		s.Stats.RTT = "27 ms"
		s.Stats.Network = SignalLowDelay
		w := ui.NewTester(s.View, 784, 462)
		w.SetScale(1.25)
		w.SetWindowActive(true)
		for _, size := range [][2]int{{680, 424}, {640, 360}, {568, 320}, {512, 288}, {476, 288}, {400, 280}, {320, 240}, {280, 240}} {
			w.SetSize(size[0], size[1])
			w.Frame()
			labels := []string{"全部显示屏"}
			if !watch {
				labels = append(labels, "独立窗口")
			}
			labels = append(labels, "连接信息", "控制中心", "最小化", "最大化", "关闭")
			var edge float32
			for _, name := range labels {
				r, ok := w.Find(name)
				if !ok || r.X+0.5 < edge || r.W < 23 || r.H < 24 || r.X+r.W > float32(size[0])+0.5 {
					t.Fatalf("watch=%v size=%v: %s %+v after %.2f", watch, size, name, r, edge)
				}
				edge = r.X + r.W
			}
			if watch && w.HasText("独立窗口") {
				t.Fatal("watch cannot open apps")
			}
			if err := w.Click("连接信息"); err != nil || !s.open {
				t.Fatalf("%v: unreachable signal: %v", size, err)
			}
			for _, label := range []string{"显示网络状态", "切换网络状态显示", "74.7 Mbps", "呈现帧率", "设备 ID"} {
				r, ok := w.Find(label)
				if !ok || r.H < 10 || r.X < 0 || r.Y < SessionTitleBarHeight-6 || r.X+r.W > float32(size[0])+0.5 || r.Y+r.H > float32(size[1])+0.5 {
					t.Fatalf("watch=%v size=%v: clipped %s %+v", watch, size, label, r)
				}
			}
			if watch && size[0] == 320 {
				workspacePreview(t, "OGV_TINY_WATCH", w.Image())
			}
			w.Key(0, ui.KeyEscape)
			if err := w.Click("全部显示屏"); err != nil {
				t.Fatal(size, err)
			}
			selected = -1
			if err := w.ChooseMenuItem("投影仪"); err != nil || selected != 2 {
				t.Fatal("switch", size, err)
			}
			if !watch {
				opened = 0
				if err := w.Click("独立窗口"); err != nil || opened != 1 {
					t.Fatal("apps", size, err)
				}
			}
		}
	}
}
