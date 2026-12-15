//go:build windows && mygo_retained

package main

import (
	"image/png"
	"os"
	"sync/atomic"
	"testing"

	bridge "github.com/egoist/mygo/opengvbridge"
	"github.com/egoist/mygo/ui"
	"opengv/internal/streamhud"
)

func TestViewerLayers(t *testing.T) {
	v := newViewer()
	var drawn, presented atomic.Uint64
	var pool bridge.Pool
	paint := func(w, h int, y byte) {
		pix := make([]byte, w*h*3/2)
		for i := range w * h {
			pix[i] = y
		}
		for i := w * h; i < len(pix); i++ {
			pix[i] = 128
		}
		if !v.video.Publish(pool.NV12(w, h, pix, &drawn, &presented)) {
			t.Fatal("closed source")
		}
	}
	toggled, escaped := 0, 0
	v.fullscreen = func() { toggled++ }
	v.leaveFullscreen = func() { escaped++ }
	win := ui.NewTester(v.view, 400, 300)
	defer win.Close()
	defer func() {
		if len(win.Untracked()) != 0 || len(win.StaticEffects()) != 0 {
			t.Errorf("untracked=%v static=%v", win.Untracked(), win.StaticEffects())
		}
	}()
	if !win.HasText("正在连接…") {
		t.Fatal("no initial status")
	}
	paint(16, 8, 235)
	v.status.Set("")
	sample := streamhud.Sample{Duration: "00:05:12", Transport: "UDP P2P", FPS: "2 fps", Bitrate: "639.4 Kbps", RTT: "27 ms", Interval: "31 ms", Loss: "0.0%", Resolution: "1920 × 1080"}
	v.rows.Set(sample.Rows())
	win.Frame()
	if !win.HasText("27 ms") || win.Image().RGBAAt(130, 150).R < 225 || win.Image().RGBAAt(130, 30).R > 20 {
		t.Fatal("missing frame / letterbox / HUD")
	}
	r, ok := win.Find("会话统计")
	if !ok || r.W > 100 || r.H > 136 || r.X < 285 || r.Y < 150 {
		t.Fatal("unexpected HUD bounds", r)
	}
	before := win.Stats()
	for i := range 144 {
		y := byte(16)
		if i%2 == 1 {
			y = 235
		}
		paint(16, 8, y)
		win.Frame()
	}
	after := win.Stats()
	if after.Bindings != before.Bindings || after.Measured != before.Measured || drawn.Load() != 145 {
		t.Fatalf("unexpected UI work: bindings %+d measure %+d draws %d", after.Bindings-before.Bindings, after.Measured-before.Measured, drawn.Load())
	}
	sample.RTT = "4 ms"
	v.rows.Set(sample.Rows())
	win.Frame()
	if !win.HasText("4 ms") || win.HasText("27 ms") || drawn.Load() != 145 {
		t.Fatal("HUD-only refresh failed")
	}
	win.ClickAt(ui.Point{X: r.X + 16, Y: r.Y + 15})
	if win.HasText("4 ms") {
		t.Fatal("HUD swallowed local click")
	}
	win.Key(0, ui.KeyH)
	if !win.HasText("4 ms") {
		t.Fatal("failed to restore HUD")
	}
	win.Key(0, ui.KeyF11)
	win.Key(0, ui.KeyEscape)
	if toggled != 1 || escaped != 1 {
		t.Fatal("missing local full screen shortcuts")
	}
	win.Resize(600, 300)
	paint(8, 16, 235)
	win.Frame()
	if win.Image().RGBAAt(260, 100).R < 225 || win.Image().RGBAAt(160, 100).R > 20 {
		t.Fatal("pillarbox after source resize")
	}
	win.SetScale(1.5)
	paint(16, 8, 16)
	win.Frame()
	if win.Image().RGBAAt(210, 100).R > 20 || !win.HasText("4 ms") {
		t.Fatal("stale frame after DPI change")
	}
	v.rows.Set([]string{"0 fps"})
	win.Frame()
	if win.HasText("4 ms") || !win.HasText("0 fps") {
		t.Fatal("shrinking HUD")
	}
	v.end("观看已结束")
	win.Frame()
	if win.HasText("0 fps") || !win.HasText("观看已结束") || win.Image().RGBAAt(65, 90).R > 20 {
		t.Fatal("ended viewer retained video or stats")
	}
}

func TestWatchPreview(t *testing.T) {
	v := newViewer()
	defer v.video.Close()
	var p bridge.Pool
	var draws, presents atomic.Uint64
	v.video.Publish(p.NV12(demoWidth, demoHeight, demoSweep(demoBackdrop(), 36), &draws, &presents))
	v.status.Set("")
	v.rows.Set(streamhud.Sample{Transport: "本机预览", Resolution: "1280 × 720", Duration: "00:00:08", FPS: "60 fps", Preview: true}.Rows())
	w := ui.NewTester(v.view, 960, 540)
	defer w.Close()
	if !w.HasText(streamhud.PreviewLabel) || !w.HasText("720p") {
		t.Fatal("unlabelled demonstration")
	}
	if path := os.Getenv("OGV_RETAINED_SNAPSHOT"); path != "" {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err = png.Encode(f, w.Image()); err != nil {
			t.Fatal(err)
		}
	}
}
