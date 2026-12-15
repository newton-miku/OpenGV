package desktopui

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestSessionMediaPathEvidence(t *testing.T) {
	for _, tt := range []struct {
		name, codec, path, encoder, decoder string
		preview, ended                      bool
	}{
		{"no reports", "", "", "未上报", "未检测", false, false},
		{"negotiated codec only", "H.264", "pending", "路径未确认", "检测中", false, false},
		{"generic sender metadata", "H.264 · Media Foundation", "d3d11", "路径未确认", "GPU: D3D11 硬解", false, false},
		{"sender GPU is not receiver GPU", "H.264 · NVENC", "system-memory", "H.264 · NVENC", "系统内存", false, false},
		{"sender MF hardware", "H.264 · MF 硬件", "pending", "H.264 · MF 硬件", "检测中", false, false},
		{"sender software can accompany DXGI output", "H.264 · MF 软件", "d3d11", "H.264 · MF 软件", "GPU: D3D11 硬解", false, false},
		{"HEVC NVENC", "H.265 · NVENC", "d3d11", "H.265 · NVENC", "GPU: D3D11 硬解", false, false},
		{"AV1 NVENC", "AV1 · NVENC", "pending", "AV1 · NVENC", "检测中", false, false},
		{"unknown sources", "legacy H.264 report", "GPU renderer", "路径未确认", "未检测", false, false},
		{"preview", "H.264 · NVENC", "d3d11", "未测量", "未测量", true, false},
		{"ended", "H.264 · NVENC", "d3d11", "已停止", "已停止", false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := &Session{Conn: SessionConnection{Codec: tt.codec, DecoderPath: tt.path}, Preview: tt.preview, Ended: tt.ended}
			want := [2][2]string{{"被控端编码", tt.encoder}, {"本机解码", tt.decoder}}
			if got := s.mediaPathFields(); got != want {
				t.Fatalf("media paths = %v; want %v", got, want)
			}
			surface := s.connectionFields()
			for _, field := range want {
				found := false
				for _, pair := range surface {
					found = found || pair == field
				}
				if !found {
					t.Fatalf("missing %v on %v", field, surface)
				}
			}
		})
	}
}

func TestSessionMediaPathsInWatchDetailsAndCopy(t *testing.T) {
	s := sampleSession()
	s.ViewOnly, s.ShowStats = true, true
	s.Conn.Codec, s.Conn.DecoderPath = "H.264 · NVENC", "pending"
	w := ui.NewTester(s.View, 960, 640) // No desktop, device or network session.
	require := func(want ...string) {
		t.Helper()
		for _, value := range want {
			if !w.HasText(value) {
				t.Fatalf("missing %q: %q", value, w.Texts())
			}
		}
	}
	click := func(label string) {
		t.Helper()
		if err := w.Click(label); err != nil {
			t.Fatal(err)
		}
		w.Frame()
	}
	require("观看模式", "60 fps")
	if w.HasText("被控端编码") || w.HasText("画面提交帧率") {
		t.Fatal("details leaked into compact stats")
	}
	click("连接信息")
	require("观看模式", "被控端编码", "H.264 · NVENC", "本机解码", "检测中", "解码帧率", "画面提交帧率")
	s.Conn.DecoderPath = "d3d11"
	w.Frame()
	require("观看模式", "GPU: D3D11 硬解", "H.264 · NVENC", "58.5 fps", "1.5 帧/秒", "UDP")
	s.Conn.DecoderPath = "system-memory"
	w.Frame()
	require("系统内存")
	if w.HasText("GPU: D3D11 硬解") {
		t.Fatal("retained stale hardware path after rebuild")
	}
	click("控制中心")
	if err := w.ChooseMenuItem("安全", "复制连接信息"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	for _, field := range []string{"被控端编码：H.264 · NVENC", "本机解码：系统内存", "传输方式：UDP"} {
		if !strings.Contains(w.Clipboard(), field) {
			t.Fatalf("copy missing %q: %q", field, w.Clipboard())
		}
	}
	s.Ended = true
	w.Frame()
	if !w.HasText("已停止") {
		click("连接信息")
	}
	require("已停止", "链路已断开")
	for _, stale := range []string{"H.264 · NVENC", "系统内存", "60 fps", "12 ms"} {
		if w.HasText(stale) {
			t.Fatalf("stale live value after disconnect: %q", stale)
		}
	}
}

func TestSessionPreviewNeverClaimsMeasuredMedia(t *testing.T) {
	s := sampleSession()
	s.Preview, s.ShowStats = true, true
	s.Conn.Codec, s.Conn.DecoderPath = "H.264 · NVENC", "d3d11"
	w := ui.NewTester(s.View, 960, 640)
	if !w.HasText(sessionDemoMetrics) || w.HasText("未测量") || w.HasText("GPU: D3D11 硬解") || w.HasText("H.264 · NVENC") {
		t.Fatalf("preview legend is missing or a synthetic path looks real: %q", w.Texts())
	}
	if err := w.Click("连接信息"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if !w.HasText("未测量") || !w.HasText("演示统计") || !w.HasText(sessionDemoMetrics) || w.HasText("实时统计") {
		t.Fatalf("preview panel looks live: %q", w.Texts())
	}
}
