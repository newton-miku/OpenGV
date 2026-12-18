package desktopui

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"
)

func sampleRTTTrend() RTTTrend {
	return RTTTrend{
		Samples: [30]uint16{
			11, 13, 15, 12, 14, 22, 15, 13, 16, 18,
			65535, 0, 14, 12, 16, 15, 24, 156, 31, 17,
			15, 14, 12, 0, 13, 19, 26, 14, 15, 12,
		},
		Valid: (1<<30 - 1) &^ (1<<10 | 1<<11 | 1<<23),
	}
}

func TestSessionRTTTrendClosed(t *testing.T) {
	s := sampleSession()
	s.ShowStats = true
	w := newTestWindow(t, s.View, 640, 360)
	hud := s.statsCache.rows
	if len(hud) == 0 || !w.HasText("会话统计") {
		t.Fatal("missing HUD")
	}
	before := bytes.Clone(w.Image().Pix)
	s.Stats.RTTTrend = sampleRTTTrend()
	w.refresh()
	if w.FrameRequested() || !bytes.Equal(before, w.Image().Pix) || &hud[0] != &s.statsCache.rows[0] {
		t.Fatal("closed panel: trend update changed the view or invalidated the HUD")
	}
	clickQuality(t, w, "控制中心")
	if w.HasText("延迟趋势") || w.HasText("峰值") {
		t.Fatal("trend leaked into the control center")
	}
}

func TestSessionRTTTrendVisibility(t *testing.T) {
	s := sampleSession()
	s.Stats.RTTTrend = sampleRTTTrend()
	w := newTestWindow(t, s.View, 640, 360)
	hidden := func() {
		t.Helper()
		if w.HasText("延迟趋势") || w.HasText("峰值") || w.HasText("次采样") {
			t.Fatal("unexpected trend", w.Texts())
		}
	}
	hidden()
	clickQuality(t, w, "连接信息")
	if !w.HasText("峰值 156 ms") || !w.HasText("27 次采样") {
		t.Fatal(w.Texts())
	}
	s.Stats.RTTTrend.Valid &^= 1 << 17
	w.refresh()
	if w.HasText("峰值 156 ms") || !w.HasText("峰值 31 ms") || !w.HasText("26 次采样") {
		t.Fatal("discarded spike still affects the panel", w.Texts())
	}
	// Ignore the unused high bits and stale payload in unmeasured slots.
	for _, mask := range []uint32{0, 1 << 31, 1<<31 | 1<<30 | 1<<29} {
		s.Stats.RTTTrend.Valid = mask
		w.refresh()
		hidden()
	}
	s.Stats.RTTTrend = RTTTrend{Valid: 1<<28 | 1<<29}
	w.refresh()
	if !w.HasText("峰值 0 ms") || !w.HasText("2 次采样") {
		t.Fatal("lost real zero readings", w.Texts())
	}
	s.Stats.RTTTrend.Samples[28] = 65535
	s.Stats.RTTTrend.Valid = ^uint32(0)
	w.refresh()
	if !w.HasText("峰值 65535 ms") || w.HasText("次采样") {
		t.Fatal(w.Texts())
	}
	s.Preview = true
	w.refresh()
	hidden()
	s.Preview = false
	for _, route := range []string{"  ", SessionTransportUnavailable} {
		s.Conn.Transport = route
		w.refresh()
		hidden()
	}
	s.Conn.Transport = "UDP"
	w.refresh()
	if !w.HasText("峰值 65535 ms") {
		t.Fatal("trend did not return on a live path")
	}
	s.Ended = true
	w.refresh()
	hidden()
}

// Measure the painted bars, not just the peak text. In particular a gap
// must be blank even when higher values flank it or its payload is nonzero.
func TestSessionRTTTrendBars(t *testing.T) {
	s := sampleSession()
	trend := &s.Stats.RTTTrend
	trend.Valid = 1<<0 | 1<<8 | 1<<10 | 1<<27 | 1<<29
	trend.Samples[0], trend.Samples[8], trend.Samples[9], trend.Samples[10] = 12, 200, 65535, 100
	trend.Samples[29] = 25
	w := newTestWindow(t, s.View, 784, 462)
	clickQuality(t, w, "连接信息")
	for _, scale := range []float32{1, 1.25, 1.5, 2} {
		w.SetScale(scale)
		w.Frame()
		r := qualityNode(t, w, ui.RoleImage, "往返延迟趋势图").Bounds
		img := w.Image()
		var heights [30]int
		for i := range heights {
			// Sample the middle of the slot (4 DIP padding, 3 DIP gap).
			x := int((r.X + 2.5 + (float32(i)+0.5)*(r.W-5)/30) * scale)
			for y := int(r.Y * scale); y < int((r.Y+r.H)*scale); y++ {
				pixel := img.RGBAAt(x, y)
				if int(pixel.B)-int(pixel.R) > 80 {
					heights[i]++
				}
			}
			if (heights[i] > 0) != (trend.Valid&(1<<i) != 0) {
				t.Fatalf("scale %.2f: wrong coverage at slot %d: %v", scale, i, heights)
			}
		}
		if !w.HasText("峰值 200 ms") || heights[8] < int(20*scale) || heights[10] >= heights[8] ||
			heights[10] <= heights[29] || heights[29] <= heights[27] {
			t.Fatalf("scale %.2f: lost spike or wrong order: %v", scale, heights)
		}
	}
}

// OGV_RTT_TREND_PREVIEW and OGV_RTT_TREND_TINY optionally name new PNGs.
// Both use only in-memory fixtures, not a real or demo session.
func TestSessionRTTTrendLayout(t *testing.T) {
	frame := sampleWindowFrame(true)
	for _, tc := range []struct {
		width, height int
		scale         float32
	}{
		{784, 462, 1.25},
		{640, 360, 2},
		{512, 288, 1.5},
		{320, 240, 1},
		{280, 240, 1.75},
	} {
		t.Run(fmt.Sprintf("%dx%d@%.2f", tc.width, tc.height, tc.scale), func(t *testing.T) {
			s := sampleSession()
			s.Frame, s.FrameWidth, s.FrameHeight = frame, 1080, 792
			s.Stats.Network = SignalLowDelay
			s.Stats.VideoBytes, s.Stats.VideoKbps = 579600000, 18400
			s.ViewOnly = tc.width <= 320
			w := newTestWindow(t, s.View, tc.width, tc.height)
			w.SetScale(tc.scale)
			clickQuality(t, w, "连接信息")
			const toggle = "切换网络状态显示"
			panel := qualityNode(t, w, ui.RolePopup, "").Bounds
			sw, _ := w.Find(toggle)
			canvas, _ := w.Find("远程画面")
			s.Stats.RTTTrend = sampleRTTTrend()
			w.refresh()
			plot := qualityNode(t, w, ui.RoleImage, "往返延迟趋势图").Bounds
			if got := qualityNode(t, w, ui.RolePopup, "").Bounds; panel != got || panel.W > 312 || panel.H > 380 {
				t.Fatalf("popover changed: %v -> %v", panel, got)
			}
			if got, ok := w.Find(toggle); !ok || got != sw || sw.W < 40 || sw.H < 20 {
				t.Fatalf("switch moved or clipped: %v -> %v", sw, got)
			}
			if got, ok := w.Find("远程画面"); !ok || got != canvas {
				t.Fatalf("video moved: %v -> %v", canvas, got)
			}
			if r, ok := w.Find("设备 ID"); !ok || r.H < 10 || r.Y < plot.Y+plot.H {
				t.Fatal("first connection detail clipped", r, plot)
			}
			if plot.W < 180 || plot.H < 14 || plot.Y < sw.Y+sw.H || plot.Y+plot.H > panel.Y+panel.H {
				t.Fatalf("plot clipped: %v in %v, toggle %v", plot, panel, sw)
			}
			if tc.height >= 270 {
				if r, ok := w.Find("2.30 MB/s · 共 579.6 MB"); !ok || r.H < 10 || r.Y < plot.Y+plot.H || r.X+r.W > panel.X+panel.W {
					t.Fatal("missing or clipped traffic", r, plot, panel)
				}
			}
			if tc.width == 784 {
				workspacePreview(t, "OGV_RTT_TREND_PREVIEW", w.Image())
			}
			if tc.width == 280 {
				workspacePreview(t, "OGV_RTT_TREND_TINY", w.Image())
			}
			// Check the longest possible peak alongside a two-digit sample count.
			s.Stats.RTTTrend.Samples[17] = 65535
			w.refresh()
			left := plot.X
			for _, label := range []string{"延迟趋势 · 近 30 秒", "27 次采样", "峰值 65535 ms"} {
				r, ok := w.Find(label)
				if !ok || r.H < 10 || r.X < left-0.5 || r.X+r.W > plot.X+plot.W+0.5 || r.Y+r.H > plot.Y+0.5 {
					t.Fatalf("bad trend header %q: %v above %v", label, r, plot)
				}
				left = r.X + r.W
			}
			clickQuality(t, w, toggle)
			if !s.open || !s.ShowStats {
				t.Fatal("switch no longer reachable")
			}
			w.Scroll(plot.Center(), 0, 1800)
			w.Frame()
			if r, ok := w.Find("分辨率"); !ok || r.H < 9 {
				t.Fatal("details unreachable by scrolling over chart", r)
			}
			if got, ok := w.Find(toggle); !ok || got != sw {
				t.Fatal("switch scrolled away", got)
			}
			w.Key(0, ui.KeyEscape)
			if s.open || !w.HasText("会话统计") || w.HasText("延迟趋势") || w.HasText("峰值") {
				t.Fatal("trend escaped into HUD", w.Texts())
			}
		})
	}
}

func TestSessionVideoTraffic(t *testing.T) {
	for _, tc := range []struct {
		total         uint64
		kbps          float64
		bitrate, want string
	}{
		{0, 0, "", ""},
		{125000, 0, "", "共 125.0 kB"},
		{125000, 0, "0.0 Kbps", "0 B/s · 共 125.0 kB"},
		{999, 0.8, "0.8 Kbps", "100 B/s · 共 999 B"},
		{1000, 8, "8.0 Kbps", "1.00 kB/s · 共 1.00 kB"},
		{1 << 32, 8000, "8.0 Mbps", "1.00 MB/s · 共 4.29 GB"},
		{^uint64(0), 500000, "500.0 Mbps", "62.5 MB/s · 共 18.4 EB"},
	} {
		stats := SessionStats{VideoBytes: tc.total, VideoKbps: tc.kbps, Bitrate: tc.bitrate}
		if got := stats.videoTraffic(); got != tc.want {
			t.Fatalf("got %q, want %q", got, tc.want)
		}
	}
	s := sampleSession()
	s.ShowStats = true
	w := newTestWindow(t, s.View, 640, 360)
	before := bytes.Clone(w.Image().Pix)
	s.Stats.VideoBytes, s.Stats.VideoKbps = 3800000, 18400
	w.refresh()
	if !bytes.Equal(before, w.Image().Pix) {
		t.Fatal("byte counters invalidated the HUD")
	}
	clickQuality(t, w, "连接信息")
	if !w.HasText("2.30 MB/s · 共 3.80 MB") {
		t.Fatal("no video accounting")
	}
	s.Preview = true
	w.refresh()
	if w.HasText("视频接收") || w.HasText("3.80 MB") {
		t.Fatal("demo used live bytes")
	}
	s.Preview = false
	s.Ended = true
	w.refresh()
	if w.HasText("视频接收") || w.HasText("3.80 MB") {
		t.Fatal("stale traffic")
	}
}
