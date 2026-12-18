package desktopui

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// A real click and drag in the covered corner must use the original
// projection, not hit an invisible local button or persist an opt-out.
func TestSessionStatsAvoidsPointer(t *testing.T) {
	for _, full := range []bool{false, true} {
		s := sampleSession()
		s.IsFullscreen = func() bool { return full }
		s.ShowStats = true
		s.OnStatsChanged = func(bool) { t.Fatal("hover changed saved preference") }
		s.setVideoScale(sessionScaleStretch)
		img := image.NewRGBA(image.Rect(0, 0, 800, 480))
		bg := color.RGBA{R: 70, G: 120, B: 180, A: 255}
		draw.Draw(img, img.Bounds(), image.NewUniform(bg), image.Point{}, draw.Src)
		s.Frame, s.FrameWidth, s.FrameHeight = ui.NewBitmap(img), 800, 480
		var downs, ups int
		s.OnInput = func(in SessionInput) bool {
			switch in.Event.Kind {
			case ui.InputPointerDown:
				downs++
				if !in.Inside || in.X < 54000 || in.Y < 48000 {
					t.Fatal(in)
				}
			case ui.InputPointerUp:
				ups++
			}
			return true
		}
		w := newTestWindow(t, s.View, 800, 480)
		w.SetFocused(true)
		w.SetWindowActive(true)
		for _, scale := range []float32{1, 1.25, 1.5, 2} {
			w.SetScale(scale)
			w.MoveTo(ui.Point{X: 350, Y: 250})
			w.Frame()
			before, ok := w.Find("远程画面")
			if !ok || !w.HasText("会话统计") {
				t.Fatalf("canvas or HUD missing: %q", w.Texts())
			}
			r, ok := w.Find("会话统计")
			if !ok {
				t.Fatal("HUD")
			}
			x, y := r.X+r.W/2, r.Y+r.H/2
			pixel := func() color.RGBA { return w.Image().RGBAAt(int(x*scale), int(y*scale)) }
			if pixel() == bg {
				t.Fatal("invisible stats")
			}
			w.MoveTo(ui.Point{X: x, Y: y})
			if w.HasText("会话统计") || pixel() != bg {
				t.Fatalf("%v @%.2f blocked at %.1f,%.1f: %+v, %q", full, scale, x, y, pixel(), w.Texts())
			}
			n := downs
			w.Press(ui.Point{X: x, Y: y}, 0)
			w.MoveTo(ui.Point{X: x + 5, Y: y + 17})
			w.Release(ui.Point{X: x + 5, Y: y + 17})
			if downs != n+1 || ups != downs || !s.inputArmed {
				t.Fatalf("drag: %d/%d armed=%v", downs, ups, s.inputArmed)
			}
			w.MoveTo(ui.Point{X: 350, Y: 250})
			if after, ok := w.Find("远程画面"); !ok || after != before || !w.HasText("会话统计") || pixel() == bg {
				t.Fatalf("canvas shifted or HUD didn't return: %v %v", after, before)
			}
		}
	}
}

func TestSessionSignalQuickStats(t *testing.T) {
	s := sampleSession()
	s.QualityAutomatic, s.QualityControl = true, true
	s.LocalDisplayHz, s.HostDisplayHz = 165, 144
	s.QualityAppliedKbps, s.QualityAppliedFPS = 18750, 90
	s.Conn.Transport = "UDP P2P"
	s.Conn.PathEvidence = "IPv4 反射候选直连"
	s.Stats.Network = SignalElevatedDelay
	s.Stats.RTT = "95 ms"
	s.Stats.PresentFPS = "57.2 fps"
	s.Stats.PresentGapP95, s.Stats.PresentGapMax = "18.37 ms", "29.10 ms"
	s.Stats.InputWaitP95, s.Stats.InputWriteP95 = "0.11 ms", "1.23 ms"
	s.Stats.DecodeMS = "3.19 ms"
	s.Stats.DecodeQueueP95 = "0.23 ms"
	s.Stats.VideoWriteP95, s.Stats.CaptureWriteP95 = "0.35 ms", "5.60 ms"
	s.PeerName = "Studio-PC · 演示"
	s.Frame, s.FrameWidth, s.FrameHeight = sampleWindowFrame(true), 1080, 792
	var saved []bool
	s.OnStatsChanged = func(b bool) { saved = append(saved, b) }
	w := newTestWindow(t, s.View, 784, 462)
	w.SetScale(1.25)
	w.SetFocused(true)
	click := func(label string) {
		t.Helper()
		if err := w.Click(label); err != nil {
			t.Fatal(label, err, w.Texts())
		}
		w.Frame()
	}
	click("连接信息")
	for _, label := range []string{"往返延迟", "95 ms", "接收码率", "18.4 Mbps", "呈现帧率", "57.2 fps", "延迟偏高", "切换网络状态显示", "设备 ID"} {
		r, ok := w.Find(label)
		if !ok || r.X < 0 || r.Y < 0 || r.X+r.W > 785 || r.Y+r.H > 463 || r.W == 0 || r.H == 0 {
			t.Fatalf("missing or clipped %s %v", label, r)
		}
	}
	workspacePreview(t, "OGV_SIGNAL_PREVIEW", w.Image())
	if !w.HasText("编码目标") || !w.HasText("18.75 Mbps · 90 FPS") || !w.HasText("本机 165 Hz / 对端 144 Hz") {
		t.Fatal("missing display modes or confirmed target")
	}
	click("切换网络状态显示")
	if !w.HasText("解码排队 P95") || !w.HasText("0.23 ms") {
		t.Fatal("missing decode queue sample")
	}
	if !w.HasText("呈现间隔 P95") || !w.HasText("18.37 ms") || !w.HasText("最长呈现间隔") || !w.HasText("29.10 ms") {
		t.Fatal("missing DXGI interval diagnostics")
	}
	for _, value := range s.statFields() {
		if value == "18.37 ms" || value == "29.10 ms" || value == "0.23 ms" {
			t.Fatal("diagnostics should not expand the HUD")
		}
	}
	if !s.open || !s.ShowStats || len(saved) != 1 || !saved[0] {
		t.Fatal("switch", s.open, saved)
	}
	click("切换网络状态显示")
	s.Stats.InputWaitP95, s.Stats.InputWriteP95 = "", ""
	s.Stats.Network = SignalLowDelay
	s.Stats.RTT = "8 ms"
	w.refresh()
	if !w.HasText("低延迟") || w.HasText("95 ms") || !w.HasText("1.23 ms") || !w.HasText("0.11 ms") || !w.HasText("5.60 ms") || !w.HasText("0.35 ms") || !w.HasText("采集后至写完 P95") {
		t.Fatal(w.Texts())
	}
	box, _ := w.Find("设备 ID")
	w.Scroll(ui.Point{X: box.X + 10, Y: box.Y + 5}, 0, 1800)
	w.Frame()
	for _, label := range []string{"输入排队 P95", "输入写出 P95", "1.23 ms", "0.11 ms", "切换网络状态显示"} {
		if r, ok := w.Find(label); !ok || r.Y < 0 || r.Y+r.H > 463 || r.H < 9 {
			t.Fatalf("not reachable %s: %v", label, r)
		}
	}
	w.Key(0, ui.KeyEscape)
	click("连接信息")
	if w.HasText("输入排队 P95") || w.HasText("输入写出 P95") || w.HasText("0.11 ms") || w.HasText("1.23 ms") {
		t.Fatal("stale input")
	}
	s.Conn.Transport = SessionTransportUnavailable
	w.refresh()
	if w.HasText("低延迟") {
		t.Fatal("unavailable path still marked good")
	}
	s.Ended = true
	w.refresh()
	if w.HasText("8 ms") || w.HasText("18.37 ms") || w.HasText("29.10 ms") || w.HasText("切换网络状态显示") || !w.HasText("已断开") {
		t.Fatal(w.Texts())
	}
}

func TestSessionSignalNeedsEvidence(t *testing.T) {
	s := sampleSession()
	for sig, bars := range map[NetworkSignal]int{SignalUnknown: 0, SignalLowDelay: 3, SignalElevatedDelay: 2, SignalHighDelay: 1, SignalFrameLoss: 2, SignalHighFrameLoss: 1} {
		s.Stats.Network = sig
		if _, _, got := s.signalStatus(); got != bars {
			t.Fatal(sig, got)
		}
	}
	s.Stats.Network = SignalLowDelay
	s.Preview = true
	if name, _, lit := s.signalStatus(); name != sessionDemoMetrics || lit != 0 {
		t.Fatal(name, lit)
	}
	s.Preview = false
	s.Conn.Transport = ""
	if _, _, lit := s.signalStatus(); lit != 0 {
		t.Fatal(lit)
	}
}

func TestSessionHUDKeepsNoticeAccessible(t *testing.T) {
	f := newMouseFixture(t)
	f.DisplayNotice = "被控端未切换显示屏，已保留原画面"
	f.ShowStats = true
	f.w.refresh()
	qualityNode(t, f.w, ui.RoleGroup, "远程画面")
	qualityNode(t, f.w, ui.RoleText, f.DisplayNotice)
	f.controlBarHidden = true
	f.w.refresh()
	qualityNode(t, f.w, ui.RoleText, f.DisplayNotice)
}

// The full window is 800x580 with a 40 DIP title. A 16:9 video leaves
// 45 DIP above and below. Reuse that space without changing projection.
func TestSessionHUDUsesLetterbox(t *testing.T) {
	f := newMouseFixture(t)
	f.ShowStats = true
	pic := image.NewRGBA(image.Rect(0, 0, 160, 90))
	bg := color.RGBA{R: 70, G: 120, B: 180, A: 255}
	draw.Draw(pic, pic.Bounds(), image.NewUniform(bg), image.Point{}, draw.Src)
	f.Frame, f.FrameWidth, f.FrameHeight = ui.NewBitmap(pic), 160, 90
	w := f.w
	w.SetWindowActive(true)
	w.Resize(800, 580)
	w.MoveTo(ui.Point{X: 300, Y: 220})
	for _, scale := range []float32{1, 1.25, 1.5, 2} {
		w.SetScale(scale)
		f.setVideoScale(sessionScaleFit)
		w.refresh()
		r, ok := w.Find("会话统计")
		if !ok || r.H != 32 || r.Y < 535 || r.Y+r.H > 580 || r.X+r.W > 800 {
			t.Fatal("overlapping black band", r)
		}
		for _, label := range []string{"60 fps", "18.4 Mbps", "12 ms", "0.2% loss", "2K"} {
			cell, ok := w.Find(label)
			if !ok || cell.Y < r.Y || cell.Y+cell.H > r.Y+r.H || cell.X < r.X || cell.X+cell.W > r.X+r.W {
				t.Fatalf("bad cell %q: %v for %v", label, cell, r)
			}
		}
		if got := w.Image().RGBAAt(int(745*scale), int(525*scale)); got != bg {
			t.Fatal("covered actual video", got)
		}
		w.MoveTo(ui.Point{X: r.X + 20, Y: r.Y + 4})
		if w.HasText("会话统计") {
			t.Fatal("corner did not yield")
		}
		w.MoveTo(ui.Point{X: 640, Y: 300})
		for _, mode := range []sessionScale{sessionScaleStretch, sessionScaleFill} {
			f.setVideoScale(mode)
			w.refresh()
			r, ok = w.Find("会话统计")
			if !ok || r.W != 96 || r.H != 136 || r.X != 694 || r.Y != 434 {
				t.Fatalf("wrong corner %v: %v", mode, r)
			}
		}
	}
}

func TestSessionHUDSingleRowLetterbox(t *testing.T) {
	// Below the 40 DIP title, the fitted image spans [60, 510).
	// The 20 DIP bottom margin fits one row even in a regular window.
	f := newMouseFixture(t)
	pic := image.NewRGBA(image.Rect(0, 0, 160, 90))
	draw.Draw(pic, pic.Bounds(), image.White, image.Point{}, draw.Src)
	f.Frame, f.FrameWidth, f.FrameHeight = ui.NewBitmap(pic), 160, 90
	w := f.w
	w.Resize(800, 530)
	w.SetWindowActive(true)
	click := func() SessionInput {
		t.Helper()
		f.events = nil
		w.ClickAt(ui.Point{X: 600, Y: 480})
		if len(f.events) != 2 || f.events[0].Event.Kind != ui.InputPointerDown ||
			f.events[1].Event.Kind != ui.InputPointerUp || !f.events[0].Inside {
			t.Fatalf("click did not reach video: %+v", f.events)
		}
		return f.events[0]
	}
	for _, scale := range []float32{1, 1.25, 1.5, 2} {
		w.SetScale(scale)
		f.setStatsVisible(false)
		w.refresh()
		canvas, ok := w.Find("远程画面")
		if !ok || w.HasText("会话统计") {
			t.Fatalf("scale %g: unexpected canvas or HUD", scale)
		}
		before := click()
		img := w.Image()
		start, end := img.PixOffset(0, int(60*scale)), img.PixOffset(0, int(510*scale))
		video := bytes.Clone(img.Pix[start:end])
		f.setStatsVisible(true)
		w.refresh()
		r, ok := w.Find("会话统计")
		if !ok || r.H != 16 || r.Y < 510 || r.Y+r.H > 530 || r.X < 0 || r.X+r.W > 800 {
			t.Fatalf("scale %g: HUD outside single-row letterbox: %+v", scale, r)
		}
		for _, label := range []string{"60 fps", "18.4 Mbps", "12 ms", "0.2% loss"} {
			cell, ok := w.Find(label)
			if !ok || cell.Y < r.Y || cell.Y+cell.H > r.Y+r.H || cell.X < r.X || cell.X+cell.W > r.X+r.W {
				t.Fatalf("scale %g: %q at %+v outside HUD %+v", scale, label, cell, r)
			}
		}
		if got, ok := w.Find("远程画面"); !ok || got != canvas {
			t.Fatalf("scale %g: HUD shifted canvas from %+v to %+v", scale, canvas, got)
		}
		if !bytes.Equal(video, w.Image().Pix[start:end]) {
			t.Fatalf("scale %g: HUD changed video pixels", scale)
		}
		if after := click(); after.X != before.X || after.Y != before.Y {
			t.Fatalf("scale %g: HUD changed click from %d,%d to %d,%d", scale, before.X, before.Y, after.X, after.Y)
		}
		centers := 0
		for _, n := range w.AccessAll() {
			if n.Name == "控制中心" && (n.Role == ui.RoleMenuButton || n.Role == ui.RoleButton) {
				centers++
				if n.Offscreen || n.Bounds.Y+n.Bounds.H > SessionTitleBarHeight {
					t.Fatalf("control center outside title bar: %+v", n.Bounds)
				}
			}
		}
		if centers != 1 {
			t.Fatalf("scale %g: got %d control centers, want 1", scale, centers)
		}
	}
}

func TestSessionSignalDisplayModes(t *testing.T) {
	s := sampleSession()
	s.QualityAutomatic, s.LocalDisplayHz, s.HostDisplayHz = true, 165, 144
	has := func(label string) bool {
		for _, field := range s.connectionFields() {
			if field[0] == "屏幕刷新率" {
				return field[1] == label
			}
		}
		return label == ""
	}
	if !has("本机 165 Hz / 对端 144 Hz") {
		t.Fatal(s.connectionFields())
	}
	for _, row := range s.statFields() {
		if strings.Contains(row, "Hz") {
			t.Fatalf("screen mode leaked into HUD: %s", row)
		}
	}
	s.HostDisplayHz = 0
	if !has("本机 165 Hz") {
		t.Fatal(s.connectionFields())
	}
	s.ViewOnly = true
	if !has("") {
		t.Fatal("viewer claimed a measurement")
	}
	s.ViewOnly, s.Ended = false, true
	if !has("") {
		t.Fatal("ended session retained a display reading")
	}
}
