package desktopui

import (
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestSessionLayerRefresh(t *testing.T) {
	s := sampleSession()
	s.ShowStats = true
	s.FrameWidth, s.FrameHeight = 960, 600
	frame := func(bg color.RGBA) {
		img := image.NewRGBA(image.Rect(0, 0, 960, 600))
		draw.Draw(img, img.Bounds(), image.NewUniform(bg), image.Point{}, draw.Src)
		s.Frame = ui.NewBitmap(img)
	}
	frame(color.RGBA{R: 255, A: 255})
	w := newTestWindow(t, s.View, 960, 640)
	if w.Image().RGBAAt(400, 300).R < 240 {
		t.Fatal("first frame")
	}
	before := s.statFields()
	frame(color.RGBA{B: 255, A: 255})
	w.refresh()
	if w.Image().RGBAAt(400, 300).B < 240 || &before[0] != &s.statFields()[0] {
		t.Fatal("video should not invalidate stats")
	}
	s.Stats.Duration = "00:12:37"
	s.Stats.PresentFPS = "57.0 fps"
	s.Conn.Codec = "AV1 · NVENC"
	s.DisplayNotice = "测试切换"
	w.refresh()
	if !w.HasText("57 fps") || !w.HasText("00:12:37") || w.HasText("AV1 · NVENC") || !w.HasText(s.DisplayNotice) {
		t.Fatal(w.Texts())
	}
	s.ShowStats = false
	w.refresh()
	if w.HasText("57 fps") || w.Image().RGBAAt(885, 520).B < 240 {
		t.Fatal("stale overlay")
	}
}

func BenchmarkSessionStatFields(b *testing.B) {
	for _, changed := range []bool{true, false} {
		name := "stable"
		if changed {
			name = "changed"
		}
		b.Run(name, func(b *testing.B) {
			s := sampleSession()
			s.statFields()
			b.ReportAllocs()
			for b.Loop() {
				if changed {
					if s.Stats.Duration == "00:12:36" {
						s.Stats.Duration = "00:12:37"
					} else {
						s.Stats.Duration = "00:12:36"
					}
				}
				s.statFields()
			}
		})
	}
}

func TestCompactSessionStats(t *testing.T) {
	s := sampleSession()
	s.ShowStats = true
	s.Conn.Transport = "UDP P2P"
	s.Stats = SessionStats{Duration: "00:05:12", FPS: "31 fps", SubmitFPS: "28 fps", PresentFPS: "2 fps", Bitrate: "639.4 Kbps", RTT: "27 ms", FrameInterval: "31 ms", Loss: "0.0%", Resolution: "1920 × 1080"}
	if got := strings.Join(s.statFields(), "|"); got != "00:05:12|UDP P2P|2 fps|639.4 Kbps|27 ms|31 ms frm.|0.0% loss|1080p" {
		t.Fatal(got)
	}
	img := image.NewRGBA(image.Rect(0, 0, 960, 600))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	s.Frame = ui.NewBitmap(img)
	s.FrameWidth, s.FrameHeight = 960, 600
	w := newTestWindow(t, s.View, 960, 640)
	r, ok := w.Find("会话统计")
	if !ok || r.W > 100 || r.H > 136 {
		t.Fatal(r)
	}
	if path := os.Getenv("OGV_STATS_SNAPSHOT"); path != "" {
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err = png.Encode(f, w.Image().SubImage(image.Rect(830, 475, 960, 640))); err != nil {
			t.Fatal(err)
		}
	}
	s.Stats = SessionStats{PresentFPS: "0.0 fps", FPS: "30 fps", RTT: "12 ms"}
	if got := strings.Join(s.statFields(), "|"); got != "UDP P2P|0 fps|12 ms" {
		t.Fatal(got)
	}
	s.Ended = true
	if got := strings.Join(s.statFields(), "|"); got != "链路已断开" {
		t.Fatal(got)
	}
}

// The native presenter owns all live pixels. The headless UI must expose
// the picture through alpha while keeping local controls and input active.
func TestNativeSessionVideo(t *testing.T) {
	s := sampleSession()
	s.NativeVideo = true
	type layout struct {
		top   float32
		fit   ui.Fit
		scale float32
	}
	var last layout
	var layouts int
	s.OnVideoLayout = func(top float32, fit ui.Fit, scale float32) {
		last = layout{top, fit, scale}
		layouts++
	}
	var events []SessionInput
	s.OnInput = func(in SessionInput) bool { events = append(events, in); return true }
	w := newTestWindow(t, s.View, 960, 640)
	w.SetFocused(true)
	if !w.HasText("等待远端画面") || w.Image().RGBAAt(480, 340).A == 0 {
		t.Fatal("missing opaque placeholder before first native picture")
	}
	s.FrameWidth, s.FrameHeight = 800, 600
	w.refresh()
	img := w.Image()
	if w.HasText("等待远端画面") || img.RGBAAt(480, 340).A != 0 || img.RGBAAt(480, 20).A == 0 || !w.HasText("控制中心") {
		t.Fatal("native picture covered or local title missing")
	}
	if want := (layout{SessionTitleBarHeight, ui.Contain, 1}); last != want {
		t.Fatalf("initial native layout %+v, want %+v", last, want)
	}
	w.ClickAt(ui.Point{X: 20, Y: 340})
	if len(events) != 0 || s.inputArmed {
		t.Fatal("letterbox click enabled native input")
	}
	w.ClickAt(ui.Point{X: 480, Y: 340})
	if len(events) != 2 || events[0].Event.Kind != ui.InputPointerDown || events[1].Event.Kind != ui.InputPointerUp ||
		!events[0].Inside || events[0].X != 32768 || events[0].Y != 32768 {
		t.Fatalf("native picture center: %+v", events)
	}
	before := layouts
	s.Stats.Duration = "00:12:37"
	w.refresh()
	if layouts != before {
		t.Fatal("unrelated update reapplied native layout")
	}
	w.Resize(800, 540)
	if layouts == before {
		t.Fatal("resize did not reach native presenter")
	}
	w.SetScale(1.5)
	w.SetZoom(1.25)
	if want := (layout{SessionTitleBarHeight, ui.Contain, 1.875}); last != want {
		t.Fatalf("zoomed native layout %+v, want %+v", last, want)
	}
	s.setVideoScale(sessionScaleStretch)
	s.controlBarHidden = true
	w.refresh()
	if want := (layout{0, ui.FillBox, 1.875}); last != want || w.Image().RGBAAt(600, 20).A != 0 {
		t.Fatalf("hidden title left native inset or stale pixels: %+v, want %+v", last, want)
	}
	s.Ended = true
	w.refresh()
	if w.Image().RGBAAt(600, 405).A == 0 || s.inputArmed {
		t.Fatal("ended session still exposes the presenter or permits input")
	}
}
