package desktopui

import (
	"image"
	"image/png"
	"os"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"opengv/internal/proto"
)

// Only synthetic, in-memory pixels are used in the optional previews.
func workspacePreview(t *testing.T, key string, img *image.RGBA) {
	t.Helper()
	if path := os.Getenv(key); path != "" {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err = png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
	}
}

func sampleWindowFrame(dark bool) *ui.Bitmap {
	w := ui.NewTester(func() {
		bg, fg, accent := style.RGB(0xF3, 0xF6, 0xFA), colTxt, colBlueD
		if dark {
			bg, fg, accent = style.RGB(0x1A, 0x24, 0x37), colWhite, style.RGB(0x6C, 0xD9, 0xC2)
		}
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(bg), style.Padding(20), style.Gap(14)).Children(func() {
			if dark {
				ui.Text("OpenGV     /     session.go").Style(style.FontSize(15), style.TextColor(fg))
				for i, n := range []float32{230, 162, 92, 183, 126, 209, 165, 99, 88, 163, 120} {
					x := float32((i % 3) * 15)
					ui.Row().Style(style.Padding(0, x, 0, x), style.Height(5), style.Gap(5)).Children(func() {
						ui.Box().Style(style.Width(30), style.Height(5), style.Radius(2), style.Background(accent))
						ui.Box().Style(style.Width(n), style.Height(5), style.Radius(2), style.Background(style.RGB(0x7C, 0x9B, 0xCA)))
					})
				}
				return
			}
			ui.Text("年度计划    /    项目进度").Style(style.FontWeight(style.Bold), style.FontSize(18), style.TextColor(fg))
			ui.Row().Style(style.Width(style.Fill), style.Height(125), style.Align(style.End), style.Padding(12), style.Gap(14), style.Radius(6), style.Background(colWhite)).Children(func() {
				for _, n := range []float32{45, 33, 55, 62, 72, 54, 88, 87, 98} {
					ui.Box().Style(style.Width(22), style.Height(n), style.Radius(3), style.Background(accent))
				}
			})
			for _, n := range []float32{278, 222, 246} {
				ui.Box().Style(style.Width(n), style.Height(5), style.Radius(2), style.Background(colLine))
			}
		})
	}, 360, 264)
	defer w.Close()
	w.SetScale(3)
	w.Frame()
	return ui.NewBitmap(w.Image())
}

func TestSessionDisplayTabsAndFullscreen(t *testing.T) {
	s := sampleSession()
	s.Displays = []string{"设计主屏", "文档副屏", "竖屏", "会议室", "投影仪"}
	s.DisplayName = s.Displays[0]
	var requests []int
	s.OnSelectDisplay = func(i int) { requests = append(requests, i); s.DisplayBusy = true }
	full, apps := false, 0
	s.IsFullscreen = func() bool { return full }
	s.OnAppWindows = func() { apps++ }
	s.Frame, s.FrameWidth, s.FrameHeight = sampleWindowFrame(false), 1080, 792
	s.OnInput = func(SessionInput) bool { return true }
	resets := 0
	s.OnInputReset = func() { resets++ }
	w := newTestWindow(t, s.View, 800, 480)
	w.SetFocused(true)
	w.ClickAt(ui.Point{X: 400, Y: 220})
	if !s.inputArmed {
		t.Fatal("input not armed")
	}
	if err := w.Click("切换到显示屏 2"); err != nil || len(requests) != 1 || requests[0] != 1 || s.DisplayIndex != 0 || resets != 1 {
		t.Fatalf("tab request: %v %v %d %d", err, requests, s.DisplayIndex, resets)
	}
	_ = w.Click("切换到显示屏 2")
	if len(requests) != 1 {
		t.Fatal("duplicate switch while awaiting first frame")
	}
	s.DisplayBusy = false
	s.DisplayIndex, s.DisplayName = 1, s.Displays[1]
	w.refresh()
	if err := w.Click("全部显示屏"); err != nil {
		t.Fatal(err, w.Texts())
	}
	if err := w.chooseMenuItem("投影仪"); err != nil || len(requests) != 2 || requests[1] != 4 {
		t.Fatal("overflow", err, requests, w.menuLabels())
	}
	s.DisplayIndex, s.DisplayName, s.DisplayBusy = 4, s.Displays[4], false
	w.refresh()
	if !w.HasText("显示屏 5") {
		t.Fatal("active monitor disappeared", w.Texts())
	}
	for _, width := range []int{800, 960, 1280, 1600} {
		w.Resize(float32(width), 520)
		w.Frame()
		prev := float32(0)
		for _, label := range []string{"切换到显示屏 5", "独立窗口", "连接信息", "控制中心", "关闭"} {
			r, ok := w.Find(label)
			if !ok || r.X < prev-1 || r.X+r.W > float32(width)+1 || r.Y < 0 || r.W < 12 {
				t.Fatalf("%d: %s out of bounds: %+v, previous right edge %.1f", width, label, r, prev)
			}
			prev = r.X + r.W
		}
	}
	w.Resize(1240, 600)
	w.MoveTo(ui.Point{X: 630, Y: 290})
	w.SetScale(1.25)
	w.Frame()
	workspacePreview(t, "OGV_DISPLAY_TABS_PREVIEW", w.Image())
	full = true
	w.refresh()
	if w.HasText("控制中心") || w.HasText("切换显示屏") || w.HasText("远控选项") {
		t.Fatal("a toolbar covers fullscreen video")
	}
	w.MoveTo(ui.Point{X: 620, Y: 2})
	w.Advance(titleDwell)
	w.Frame()
	if err := w.Click("切换到显示屏 1"); err != nil || len(requests) != 3 || requests[2] != 0 {
		t.Fatal("full-screen", err, requests)
	}
	s.DisplayBusy = false
	w.refresh()
	if err := w.Click("独立窗口"); err != nil || apps != 1 {
		t.Fatal(err, apps)
	}
	if err := w.Click("连接信息"); err != nil || !w.HasText("设备 ID") {
		t.Fatal("full-screen info", err, w.Texts())
	}
	w.Key(0, ui.KeyEscape)
	s.ViewOnly = true
	w.refresh()
	if w.HasText("独立窗口") || !w.HasText("切换到显示屏 2") {
		t.Fatal("wrong watching scope")
	}
	s.OnSelectDisplay = nil
	w.refresh()
	if w.HasText("切换到显示屏 2") {
		t.Fatal("legacy host offered a switch")
	}
}

func TestAppWindowPreviewActions(t *testing.T) {
	p := &AppWindowPicker{Peer: "Studio-PC", Windows: []proto.AppWindow{
		{ID: 1, Title: "年度计划.docx - Word", Width: 1200, Height: 832},
		{ID: 2, Title: "OpenGV — Visual Studio Code", Width: 1440, Height: 900},
		{ID: 3, Title: "会议纪要 - 记事本", Width: 815, Height: 600},
		{ID: 4, Title: "计算器", Width: 360, Height: 545, Minimized: true},
	}}
	for i, item := range p.Windows[:2] {
		p.Opened = append(p.Opened, AppWindowPreview{Title: item.Title, WindowStream: proto.WindowStream{ID: item.ID, Stream: uint32(i + 9)}, Frame: sampleWindowFrame(i == 1)})
	}
	var active, closed proto.WindowStream
	p.Activate = func(key proto.WindowStream) { active = key }
	p.Close = func(key proto.WindowStream) { closed = key }
	p.ToggleLayout = func() { p.Tiled = !p.Tiled }
	p.Open = func(proto.AppWindow) {}
	p.Refresh = func() {}
	p.Desktop = func() {}
	w := newTestWindow(t, p.View, 540, 645)
	w.SetScale(1.5)
	w.Frame()
	workspacePreview(t, "OGV_WORKSPACE_PREVIEW", w.Image())
	for _, label := range []string{"平铺窗口", "还原布局", "切回 " + p.Windows[1].Title, "关闭本地窗口 " + p.Windows[0].Title} {
		if err := w.Click(label); err != nil {
			t.Fatal(label, err, w.Texts())
		}
	}
	if p.Tiled || active != p.Opened[1].WindowStream || closed != p.Opened[0].WindowStream {
		t.Fatal("wrong proxy control", p.Tiled, active, closed)
	}
	p.Opened = append(p.Opened, AppWindowPreview{WindowStream: proto.WindowStream{ID: 5, Stream: 11}, Title: "其他窗口", Status: "远端已最小化"})
	w.Resize(420, 450)
	w.refresh()
	if !w.HasText("已达上限") || !w.HasText("远端已最小化") {
		t.Fatal(w.Texts())
	}
	for _, item := range p.Opened {
		r, ok := w.Find("切回 " + item.Title)
		if !ok || r.W < 85 || r.X < 0 || r.X+r.W > 420 {
			t.Fatal(item.Title, r)
		}
	}
}

func TestAppWindowZoomTracksPixels(t *testing.T) {
	v := &AppWindowView{Desktop: func() {}, Picker: func() {}, TogglePin: func() {}}
	s := &v.Surface
	s.Frame, s.FrameWidth, s.FrameHeight = ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 360, 264))), 360, 264
	var events []SessionInput
	s.OnInput = func(in SessionInput) bool { events = append(events, in); return true }
	w := newTestWindow(t, v.View, 800, 520)
	w.SetFocused(true)
	fits := []ui.Fit{ui.Contain, ui.Cover, ui.FillBox, ui.NaturalSize}
	for i, choice := range []string{"等比适应窗口", "等比填满窗口", "拉伸填满窗口", "原始大小"} {
		w.MoveTo(ui.Point{X: 400, Y: 12})
		w.Frame()
		if err := w.Click("窗口设置"); err != nil {
			t.Fatal(err)
		}
		if err := w.chooseMenuItem(choice); err != nil {
			t.Fatal(err)
		}
		if int(s.videoScale) != i || s.videoFit() != fits[i] || s.inputArmed || s.menuOpen {
			t.Fatalf("%s: mode %d armed=%v menu=%v", choice, s.videoScale, s.inputArmed, s.menuOpen)
		}
		events = nil
		w.ClickAt(ui.Point{X: 400, Y: 260})
		if len(events) < 2 || events[0].X != 32768 || events[0].Y != 32768 {
			t.Fatalf("%s: center mapping %+v", choice, events)
		}
		events = nil
		w.ClickAt(ui.Point{X: 20, Y: 260})
		down := false
		for _, event := range events {
			if event.Event.Kind == ui.InputPointerDown {
				down = true
			}
		}
		if down != (i == 1 || i == 2) {
			t.Fatal(choice, "wrong hit testing in side margins", events)
		}
	}
}
