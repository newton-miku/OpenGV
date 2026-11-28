package desktopui

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestTerminalViewRendersScrollbackAndStatus(t *testing.T) {
	term := &Terminal{
		Title: "OpenGV · 远程终端", Status: "已连接",
		Lines:   []string{"Microsoft Windows [版本 10.0.26100.2314]", "C:\\Users\\demo>dir"},
		Partial: "C:\\Users\\demo>",
	}
	w := ui.NewTester(term.View, 960, 620)
	for _, want := range []string{"已连接", "Microsoft Windows", "C:\\Users\\demo>dir", "发送"} {
		if !w.HasText(want) {
			t.Fatalf("terminal window is missing %q", want)
		}
	}
}

func TestPortMapViewRendersForwardedChannels(t *testing.T) {
	p := &PortMap{
		Title: "OpenGV · 端口映射", LocalPort: "13389", Target: "10.0.0.5:3389",
		Status: "正在转发 127.0.0.1:13389 → 10.0.0.5:3389", Running: true,
		Entries: []PortMapEntry{{Channel: "#1", Target: "10.0.0.5:3389", State: "已连接"}},
		OnStart: func() {}, OnStop: func() {},
	}
	w := ui.NewTester(p.View, 880, 560)
	for _, want := range []string{"正在转发", "#1", "10.0.0.5:3389", "已连接", "停止"} {
		if !w.HasText(want) {
			t.Fatalf("port map window is missing %q", want)
		}
	}
}
