package desktopui

import (
	"image"
	"image/color"
	"image/draw"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"opengv/internal/shortcut"
)

// Test all three modes with the old strip's entire hit area. It is not sufficient
// to hide an icon: a transparent button here would still swallow remote clicks.
func TestSessionUnobstructedVideo(t *testing.T) {
	s := sampleSession()
	full := false
	s.IsFullscreen = func() bool { return full }
	s.ShowStats = true
	s.setVideoScale(sessionScaleStretch) // avoid letterboxing after removing the title
	frame := image.NewRGBA(image.Rect(0, 0, 960, 600))
	bg := color.RGBA{R: 51, G: 90, B: 128, A: 255}
	draw.Draw(frame, frame.Bounds(), image.NewUniform(bg), image.Point{}, draw.Src)
	s.Frame, s.FrameWidth, s.FrameHeight = ui.NewBitmap(frame), 960, 600
	var clicks int
	s.OnInput = func(in SessionInput) bool {
		if in.Event.Kind == ui.InputPointerDown && in.Inside {
			clicks++
		}
		return true
	}
	w := newTestWindow(t, s.View, 960, 640)
	w.SetFocused(true)
	for _, mode := range []string{"window", "fullscreen", "hidden"} {
		full, s.controlBarHidden = mode == "fullscreen", mode == "hidden"
		w.refresh()
		if w.HasText("控制中心") != (mode == "window") || w.HasText("远控选项") || !w.HasText("会话统计") {
			t.Fatalf("%s: unexpected chrome: %q", mode, w.Texts())
		}
		pixels := w.Image()
		for x := 330; x <= 630; x += 15 {
			for _, y := range []int{597, 608, 625} {
				if got := pixels.RGBAAt(x, y); got != bg {
					t.Fatalf("%s: video obscured at %d,%d: %v", mode, x, y, got)
				}
			}
			before := clicks
			w.ClickAt(ui.Point{X: float32(x), Y: 608})
			if clicks != before+1 {
				t.Fatalf("%s: click at %d lost", mode, x)
			}
		}
	}
}

// MoveTo ends with a 16 ms frame and Advance ends with another.
// Keep boundary checks at the intended time since the pointer entered.
const hoverFrameTime = 2 * 16 * time.Millisecond

func TestSessionRecallTitleBar(t *testing.T) {
	for _, full := range []bool{true, false} {
		s := sampleSession()
		s.IsFullscreen = func() bool { return full }
		s.OnFullscreen = func() { full = !full }
		s.controlBarHidden = !full
		s.Shortcuts = shortcut.Defaults()
		s.Shortcuts.ControlBar, s.Shortcuts.Fullscreen = shortcut.Unbound, shortcut.Unbound
		var keys []ui.InputEvent
		w := shortcutInputWindow(t, s, &keys)
		initial, ok := w.Find("远程画面")
		if !ok || initial.Y != 0 || initial.H != 640 {
			t.Fatal(initial)
		}
		hidden := func() {
			t.Helper()
			if w.HasText("控制中心") || w.HasText("连接信息") || s.peekTitle {
				t.Fatal("unexpected title", w.Texts())
			}
		}
		w.MoveTo(ui.Point{X: 45, Y: 1})
		w.Advance(titleDwell * 2)
		hidden()
		w.MoveTo(ui.Point{X: 480, Y: 1})
		w.Advance(titleDwell - hoverFrameTime - time.Millisecond)
		hidden()
		w.MoveTo(ui.Point{X: 480, Y: 300})
		w.Advance(titleDwell)
		hidden()
		w.Press(ui.Point{X: 480, Y: 300}, 0)
		w.MoveTo(ui.Point{X: 480, Y: 1})
		w.Advance(titleDwell * 2)
		hidden()
		w.Release(ui.Point{X: 480, Y: 1})
		w.MoveTo(ui.Point{X: 480, Y: 300})
		w.MoveTo(ui.Point{X: 480, Y: 1})
		w.Advance(titleDwell)
		if !w.HasText("控制中心") {
			t.Fatal("no recovery path without shortcuts", w.Texts())
		}
		if r, ok := w.Find("远程画面"); !ok || r != initial {
			t.Fatalf("hover resized the remote surface: %+v vs %+v", r, initial)
		}
		if err := w.Click("控制中心"); err != nil {
			t.Fatal(err)
		}
		w.MoveTo(ui.Point{X: 620, Y: 100})
		if !w.HasText("控制中心") || !s.menuOpen || s.inputArmed {
			t.Fatal("menu anchor lost or leaking input", w.Texts())
		}
		if err := w.chooseMenuItem("远控选项"); err != nil {
			t.Fatal(err)
		}
		w.Frame()
		if !s.qualityOpen || s.menuOpen || s.inputArmed {
			t.Fatal("missing options or still armed")
		}
		hidden()
		w.MoveTo(ui.Point{X: 480, Y: 1})
		w.Advance(titleDwell)
		hidden()
		if err := w.Click("关闭选项"); err != nil {
			t.Fatal(err)
		}
		w.MoveTo(ui.Point{X: 480, Y: 1})
		w.Advance(titleDwell)
		if err := w.Click("连接信息"); err != nil {
			t.Fatal(err)
		}
		w.MoveTo(ui.Point{X: 550, Y: 98})
		if !s.open || !w.HasText("设备 ID") {
			t.Fatal("lost information anchor")
		}
		w.Key(0, ui.KeyEscape)
		w.MoveTo(ui.Point{X: 480, Y: 300})
		hidden()
		w.MoveTo(ui.Point{X: 480, Y: 1})
		w.Advance(titleDwell)
		if err := w.Click("控制中心"); err != nil {
			t.Fatal(err)
		}
		path := []string{"退出全屏"}
		if !full {
			path = []string{"窗口", "显示标题栏"}
		}
		if err := w.chooseMenuItem(path...); err != nil {
			t.Fatal(err)
		}
		w.MoveTo(ui.Point{X: 480, Y: 300})
		w.Frame()
		if !s.ControlBarVisible() || !w.HasText("控制中心") {
			t.Fatal("did not restore title")
		}
	}
}

func TestSessionRecallAtResizeBorder(t *testing.T) {
	for _, mode := range []string{"hidden", "fullscreen", "maximized"} {
		t.Run(mode, func(t *testing.T) {
			s := sampleSession()
			s.controlBarHidden = true
			s.IsFullscreen = func() bool { return mode == "fullscreen" }
			s.Window.IsMaximized = func() bool { return mode == "maximized" }
			var keys []ui.InputEvent
			w := shortcutInputWindow(t, s, &keys)
			var forwarded int
			s.OnInput = func(in SessionInput) bool {
				if in.Event.Kind == ui.InputPointerDown {
					forwarded++
				}
				return true
			}
			w.SetWindowActive(false)
			w.MoveTo(ui.Point{X: 480, Y: 1})
			w.Advance(2 * titleDwell)
			if s.peekTitle {
				t.Fatal("inactive window recalled title")
			}
			w.MoveTo(ui.Point{X: 480, Y: 280})
			w.SetWindowActive(true)
			w.MoveTo(ui.Point{X: 480, Y: 12})
			w.Advance(2 * titleDwell)
			if got := w.HasText("控制中心"); got != (mode == "hidden") {
				t.Fatalf("unexpected recall below the resize border: %v", got)
			}
			if mode != "hidden" {
				w.MoveTo(ui.Point{X: 480, Y: 1})
				w.Advance(2 * titleDwell)
			}
			if !w.HasText("控制中心") {
				t.Fatal("missing title")
			}
			// Press blank title space, not a named button.
			w.ClickAt(ui.Point{X: 598, Y: 22})
			if forwarded != 0 || s.inputArmed {
				t.Fatalf("recalled title leaked %d clicks", forwarded)
			}
			w.MoveTo(ui.Point{X: 480, Y: 280})
			w.ClickAt(ui.Point{X: 598, Y: 22})
			if forwarded != 1 {
				t.Fatal("hidden title still captured input")
			}
		})
	}
}

func TestSessionNoRecallDuringGame(t *testing.T) {
	s := sampleSession()
	s.OnCaptureMouse = func(bool) bool { return true }
	s.setMousePolicy(mouseGame)
	s.controlBarHidden = true
	var keys []ui.InputEvent
	w := shortcutInputWindow(t, s, &keys)
	w.ClickAt(ui.Point{X: 480, Y: 300})
	w.MoveTo(ui.Point{X: 480, Y: 1})
	w.Advance(2 * titleDwell)
	if !s.mouse.captured || w.HasText("控制中心") {
		t.Fatal("game capture was interrupted")
	}
	w.Key(ui.Shift, ui.KeyEscape)
	w.MoveTo(ui.Point{X: 480, Y: 300})
	w.MoveTo(ui.Point{X: 480, Y: 1})
	w.Advance(titleDwell)
	if s.mouse.captured || !w.HasText("控制中心") {
		t.Fatal("controls unreachable after game release")
	}
}

func TestSessionCenterCapabilities(t *testing.T) {
	s := sampleSession()
	var saves []bool
	s.ShowStats = true
	s.OnStatsChanged = func(v bool) { saves = append(saves, v) }
	fits, tools := 0, 0
	var maxed bool
	s.OnFitWindow = func() { fits++ }
	s.Window.IsMaximized = func() bool { return maxed }
	s.OnCaptureMouse = func(bool) bool { return true }
	s.OnOpenTerminal = func() { tools++ }
	s.OnOpenPortMap, s.OnOpenFiles = s.OnOpenTerminal, s.OnOpenTerminal
	var keys []ui.InputEvent
	w := shortcutInputWindow(t, s, &keys)
	choose := func(enabled bool, path ...string) {
		t.Helper()
		if err := w.Click("控制中心"); err != nil {
			t.Fatal(err)
		}
		err := w.chooseMenuItem(path...)
		if enabled && err != nil {
			t.Fatal(path, err)
		}
		if !enabled {
			if err == nil || !strings.Contains(err.Error(), "disabled") {
				t.Fatalf("expected disabled %q: %v", path, err)
			}
			w.Key(0, ui.KeyEscape)
		}
		w.Frame()
	}
	choose(true, "工具", "显示网络状态")
	choose(true, "工具", "显示网络状态")
	if len(saves) != 2 || saves[0] || !saves[1] || !s.ShowStats {
		t.Fatal(saves, s.ShowStats)
	}
	choose(true, "窗口", "适应画面比例")
	maxed = true
	choose(false, "窗口", "适应画面比例")
	choose(true, "外设", "鼠标", "游戏")
	if s.mouse.policy != mouseGame || s.mouse.captured || s.inputArmed {
		t.Fatal("policy must wait for a remote video click")
	}
	choose(true, "外设", "鼠标", "智能")
	if s.mouse.policy != mouseSmart {
		t.Fatal("could not return to smart mode")
	}
	choose(true, "工具", "文件传输")
	s.ViewOnly = true
	for _, label := range []string{"远程终端", "端口映射", "文件传输"} {
		choose(false, "工具", label)
	}
	s.ViewOnly, s.Ended = false, true
	choose(false, "工具", "远程终端")
	if fits != 1 || tools != 1 {
		t.Fatalf("fit=%d, tools=%d", fits, tools)
	}
}

// Offline preview made only from the same sample pixels bundled in the app.
func TestSessionCenterPreview(t *testing.T) {
	s := sampleSession()
	s.PeerName = "Studio-PC · 演示"
	s.Displays = []string{"显示屏 1", "显示屏 2"}
	s.DisplayName = s.Displays[0]
	s.OnSelectDisplay = func(int) {}
	s.OnSwitchDisplay = func() {}
	s.OnAppWindows = func() {}
	s.OnFullscreen = func() {}
	s.OnDisconnect = func() {}
	s.Window = WindowControls{Minimize: func() {}, ToggleMaximize: func() {}, Close: func() {}}
	s.ShowStats = true
	s.Conn.Transport = "UDP P2P"
	s.Stats.Resolution = "1920 × 1080"
	s.Stats.Duration = "00:05:12"
	s.Stats.Bitrate = "639.4 Kbps"
	s.Stats.RTT = "27 ms"
	s.Stats.Network = SignalLowDelay
	s.Stats.Loss = "0.0%"
	s.Stats.FrameInterval = "31 ms"
	s.Stats.PresentFPS = "2 fps"
	// Deliberately use an in-memory image for CI; the sample resource is
	// needed only when explicitly requesting a visual preview.
	s.Frame, s.FrameWidth, s.FrameHeight = sampleWindowFrame(true), 1080, 792
	if os.Getenv("OGV_TITLE_PREVIEW") != "" || os.Getenv("OGV_CENTER_PREVIEW") != "" {
		data, err := os.ReadFile("../../cmd/opengv/desktop_preview_clean.png")
		if err != nil {
			t.Fatal(err)
		}
		s.Frame, err = ui.DecodeBitmap(data)
		if err != nil {
			t.Fatal(err)
		}
		s.FrameWidth, s.FrameHeight = 900, 360
	}
	w := newTestWindow(t, s.View, 1200, 520)
	w.SetScale(1.25)
	w.MoveTo(ui.Point{X: 420, Y: 240})
	w.Frame()
	workspacePreview(t, "OGV_TITLE_PREVIEW", w.Image())
	for _, size := range [][2]int{{1200, 520}, {800, 480}, {960, 640}} {
		w.Resize(float32(size[0]), float32(size[1]))
		w.Frame()
		if err := w.Click("控制中心"); err != nil {
			t.Fatal(err)
		}
		w.Frame()
		if size[0] == 1200 {
			workspacePreview(t, "OGV_CENTER_PREVIEW", w.Image())
		}
		for _, label := range []string{"分辨率", "画质", "声音", "工具", "远控选项", "退出远控"} {
			r, ok := w.Find(label)
			if !ok || r.X < 0 || r.Y < 0 || r.X+r.W > float32(size[0])+1 || r.Y+r.H > float32(size[1])+1 {
				t.Fatalf("menu at %v: %s out of bounds %+v", size, label, r)
			}
		}
		w.Key(0, ui.KeyEscape)
	}
}

// A native 800-DIP minimum may include two resize borders. Use the smaller
// client area, an unusually long name, and enough displays for overflow.
func TestSessionNarrowTitle(t *testing.T) {
	for _, watch := range []bool{false, true} {
		s := sampleSession()
		s.PeerName = strings.Repeat("工作站-Office☀️", 12)
		s.ViewOnly = watch
		s.Displays = []string{"一", "二", "三", "四", "五", "六", "七"}
		s.DisplayName = s.Displays[0]
		s.OnSelectDisplay = func(int) {}
		s.OnAppWindows = func() {}
		s.Stats.Duration = "100:58:59"
		w := newTestWindow(t, s.View, 784, 462)
		for _, scale := range []float32{1, 1.25, 1.5, 2} {
			w.SetScale(scale)
			w.Frame()
			buttons := []string{"切换到显示屏 1", "切换到显示屏 2", "全部显示屏"}
			if !watch {
				buttons = append(buttons, "独立窗口")
			}
			buttons = append(buttons, "连接信息", s.Stats.Duration, "控制中心", "最小化", "最大化", "关闭")
			right := float32(0)
			for _, button := range buttons {
				r, ok := w.Find(button)
				if !ok || r.X < right-1 || r.X+r.W > 785 || r.W < 14 || r.Y < -1 || r.Y+r.H > SessionTitleBarHeight+1 {
					t.Fatalf("watch=%t scale=%.2f: missing or overlapping %s: %+v after x=%.2f", watch, scale, button, r, right)
				}
				right = r.X + r.W
			}
		}
	}
}
