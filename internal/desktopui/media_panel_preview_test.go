package desktopui

import (
	"errors"
	"flag"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
)

var mediaPanelPNG = flag.String("media-panel-preview", "", "write the offline session info preview to a new PNG")

// Render the real signal popover. No host process, window capture or remote peer.
func TestMediaPanelSyntheticPreview(t *testing.T) {
	s := sampleSession()
	s.Preview = true
	s.PeerName, s.Status = "演示设备", "离线预览"
	s.Conn = SessionConnection{DeviceID: "演示设备", Version: "演示", OS: "Windows", Transport: "演示链路"}
	s.Stats = SessionStats{}
	w := ui.NewTester(s.View, 960, 640)
	w.SetScale(1.5)
	if err := w.Click("连接信息"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	for _, text := range []string{"被控端编码", "本机解码", "未测量", "演示统计"} {
		if !w.HasText(text) {
			t.Fatalf("missing panel label: %q", text)
		}
	}
	if w.HasText("GPU: D3D11 硬解") {
		t.Fatal("demo reported real hardware measurements")
	}
	if *mediaPanelPNG == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(*mediaPanelPNG), 0755); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(*mediaPanelPNG, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		t.Fatal(err)
	}
	encoded := png.Encode(f, w.Image())
	if err := errors.Join(encoded, f.Close()); err != nil {
		t.Fatal(err)
	}
}
