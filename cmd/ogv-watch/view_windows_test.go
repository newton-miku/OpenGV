//go:build windows && mygo_retained

package main

import (
	"bytes"
	"image/png"
	"os"
	"sync/atomic"
	"testing"

	bridge "github.com/egoist/mygo/opengvbridge"
	"github.com/egoist/mygo/ui"
	"opengv/internal/streamhud"
)

func solidNV12(w, h int, y byte) []byte {
	pix := make([]byte, w*h*3/2)
	for i := range w * h {
		pix[i] = y
	}
	for i := w * h; i < len(pix); i++ {
		pix[i] = 128
	}
	return pix
}

func TestViewerLayers(t *testing.T) {
	v := newViewer()
	var drawn, presented atomic.Uint64
	var pool bridge.Pool
	paint := func(w, h int, y byte) {
		if !v.video.Publish(pool.NV12(w, h, solidNV12(w, h, y), &drawn, &presented)) {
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
	if len(v.hidden) != 1 || <-v.hidden {
		t.Fatal("missing initial watch visibility")
	}
	win.SetWindowHidden(true)
	if len(v.hidden) != 1 || !<-v.hidden {
		t.Fatal("minimize did not reach the watch worker")
	}
	// A busy decoder may miss intermediate changes, but never the final restore.
	win.SetWindowHidden(false)
	win.SetWindowHidden(true)
	win.SetWindowHidden(false)
	if len(v.hidden) != 1 || <-v.hidden {
		t.Fatal("stale watch visibility after restore")
	}
	paint(16, 8, 235)
	v.status.Set("")
	sample := streamhud.Sample{Duration: "00:05:12", Transport: "UDP P2P", FPS: "2 fps", Bitrate: "639.4 Kbps", RTT: "27 ms", Interval: "31 ms", Loss: "0.0%", Resolution: "1920 × 1080"}
	v.stats.Set(sample)
	win.Frame()
	if !win.HasText("27 ms") || win.Image().RGBAAt(130, 150).R < 225 || win.Image().RGBAAt(130, 30).R > 20 {
		t.Fatal("missing frame / letterbox / HUD")
	}
	r, ok := win.Find("会话统计")
	if !ok || r.X < 0 || r.X+r.W > 400 || r.Y < 250 || r.Y+r.H > 300 || r.H > 36 {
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
	if after.Bindings != before.Bindings || after.Measured != before.Measured || after.Arranged != before.Arranged || drawn.Load() != 145 {
		t.Fatalf("unexpected UI work: bindings %+d measure %+d arrange %+d draws %d",
			after.Bindings-before.Bindings, after.Measured-before.Measured, after.Arranged-before.Arranged, drawn.Load())
	}
	sample.RTT = "4 ms"
	v.stats.Set(sample)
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
	v.stats.Set(streamhud.Sample{FPS: "0 fps"})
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

func TestViewerSmallHUD(t *testing.T) {
	v := newViewer()
	defer v.video.Close()
	var drawn, presented atomic.Uint64
	var pool bridge.Pool
	v.video.Publish(pool.NV12(32, 18, solidNV12(32, 18, 235), &drawn, &presented))
	v.status.Set("")
	sample := streamhud.Sample{Duration: "00:05:12", Transport: "LAN P2P", FPS: "60 fps", Bitrate: "12.5 Mbps",
		RTT: "27 ms", Interval: "16.7 ms", Loss: "0.0%", Resolution: "1920 × 1080"}
	v.stats.Set(sample)
	win := ui.NewTester(v.view, 360, 240)
	defer win.Close()
	check := func(w, h, wantH float32, full, inBar bool) {
		t.Helper()
		win.Resize(w, h)
		r, ok := win.Find("会话统计")
		if !ok || r.X < 0 || r.Y < 0 || r.X+r.W > w || r.Y+r.H > h || r.H != wantH {
			t.Errorf("%.0fx%.0f: HUD bounds %+v, want height %.0f inside window", w, h, r, wantH)
		}
		if inBar {
			scale := min(w/16, h/9)
			if r.Y < (h+9*scale)/2 && r.X < (w+16*scale)/2 {
				t.Errorf("%.0fx%.0f: HUD %+v overlaps fitted video", w, h, r)
			}
		} else if r.W > streamhud.Width || r.X+r.W != w-10 || r.Y+r.H != h-10 {
			t.Errorf("%.0fx%.0f: expected a corner panel, got %+v", w, h, r)
		}
		for _, label := range []string{"60 fps", "12.5 Mbps", "27 ms", "0.0% loss"} {
			cell, found := win.Find(label)
			if !found || cell.X < r.X || cell.X+cell.W > r.X+r.W || cell.Y < r.Y || cell.Y+cell.H > r.Y+r.H {
				t.Errorf("missing or clipped %q: %+v in %+v", label, cell, r)
			}
		}
		for _, label := range []string{"00:05:12", "LAN P2P", "17 ms frm.", "1080p"} {
			if win.HasExactText(label) != full {
				t.Errorf("%.0fx%.0f: full=%t, unexpected %q visibility", w, h, full, label)
			}
		}
	}
	check(360, 240, 16, false, true)
	// Hiding the HUD must not change a single pixel of the 16:9 picture.
	shown := win.Image()
	cell, _ := win.Find("27 ms")
	win.ClickAt(ui.Point{X: cell.X + cell.W/2, Y: cell.Y + cell.H/2})
	hidden := win.Image()
	end := shown.PixOffset(0, 222)
	if win.HasText("会话统计") || !bytes.Equal(shown.Pix[:end], hidden.Pix[:end]) || bytes.Equal(shown.Pix[end:], hidden.Pix[end:]) {
		t.Fatal("click on the metric should only change the bottom letterbox")
	}
	win.Key(0, ui.KeyH)
	check(400, 300, 32, true, true)
	check(640, 240, 136, true, true)  // wide enough for a right pillar
	check(344, 201, 72, false, false) // client area can be smaller than MinWidth/MinHeight
	check(480, 270, 72, false, false)
	check(960, 540, 136, true, false)
	win.SetScale(1.5)
	check(360, 240, 16, false, true)
	win.Key(0, ui.KeyH)
	win.Resize(480, 270)
	sample.FPS, sample.Bitrate, sample.RTT = "0 fps", "0.0 Kbps", ""
	v.stats.Set(sample)
	win.Frame()
	if win.HasText("会话统计") {
		t.Fatal("resize or sample reopened hidden HUD")
	}
	win.Key(0, ui.KeyH)
	if !win.HasExactText("0 fps") || !win.HasExactText("0.0 Kbps") || !win.HasExactText("0.0% loss") || win.HasText("ms") {
		t.Fatal("missing RTT should not be filled by the frame interval; keep zero measurements", win.Texts())
	}
	if drawn.Load() != 1 || len(win.Untracked()) != 0 || len(win.StaticEffects()) != 0 {
		t.Errorf("draws=%d untracked=%v static=%v", drawn.Load(), win.Untracked(), win.StaticEffects())
	}
}

func TestWatchPreview(t *testing.T) {
	v := newViewer()
	v.preview = make(chan previewState, 1)
	defer v.video.Close()
	var p bridge.Pool
	var draws, presents atomic.Uint64
	v.video.Publish(p.NV12(demoWidth, demoHeight, demoSweep(demoBackdrop(), 36), &draws, &presents))
	v.status.Set("")
	v.stats.Set(streamhud.Sample{Transport: "本机预览", Resolution: "1280 × 720", Duration: "00:00:08", FPS: "60 fps", Preview: true})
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
	w.Resize(360, 240)
	if !w.HasText(streamhud.PreviewLabel) || !w.HasText("720p") {
		t.Fatal("compact HUD lost the demonstration label")
	}
	v.stats.Set(streamhud.Sample{Transport: "预览已暂停", FPS: "0 fps", Resolution: "1280 × 720"})
	w.Frame()
	if !w.HasText("预览已暂停") || !w.HasExactText("0 fps") || w.HasText(streamhud.PreviewLabel) {
		t.Fatal("compact HUD lost the pause status", w.Texts())
	}
}
