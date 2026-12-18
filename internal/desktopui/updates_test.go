package desktopui

import (
	"fmt"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestSoftwareUpdatesRequireCheck(t *testing.T) {
	a := &App{Version: "ci-test", Updates: SoftwareUpdates{
		Latest: "unavailable", Status: "hidden", Progress: 12,
		OnAutomatic: func(bool) { t.Fatal("unexpected change") },
		OnDownload:  func() { t.Fatal("unexpected download") },
		OnRestart:   func() { t.Fatal("unexpected restart") },
	}}
	w := basicSettingsWindow(t, a, 920, 680, 1)
	absentControl(t, w, ui.RoleSwitch, "自动更新")
	absentControl(t, w, ui.RoleButton, "查看版本与更新")
	clickQuality(t, w, "主菜单")
	clickQuality(t, w, "关于")
	if !w.HasText(a.Version) || !w.HasText("MyGo UI") || w.HasText("更新") || w.HasText(a.Updates.Latest) || w.HasText(a.Updates.Status) {
		t.Fatalf("unexpected About content: %q", w.Texts())
	}
	absentControl(t, w, ui.RoleProgress, "")
}

func TestSoftwareUpdatesAboutActions(t *testing.T) {
	var calls []string
	a := &App{Nav: navAbout, Version: "0.4.5"}
	u := &a.Updates
	u.Progress = -1
	u.OnCheck = func() { calls = append(calls, "check") }
	w := newTestWindow(t, a.View, 920, 680)
	clickQuality(t, w, "检查更新")
	busyClick := func(label string) {
		t.Helper()
		w.refresh()
		n := qualityNode(t, w, ui.RoleButton, label)
		if !n.Disabled || n.Offscreen {
			t.Fatalf("busy action %q: %+v", label, n)
		}
		before := len(calls)
		clickMediaRect(w, n.Bounds)
		if len(calls) != before {
			t.Fatalf("busy %q invoked a callback", label)
		}
	}
	u.Busy, u.Status = true, "正在检查更新"
	busyClick("检查更新")
	absentControl(t, w, ui.RoleProgress, "")
	u.Busy, u.Status, u.Latest = false, "发现新版本", "v0.4.6-beta2"
	u.OnDownload = func() { calls = append(calls, "download") }
	w.refresh()
	absentControl(t, w, ui.RoleButton, "检查更新")
	clickQuality(t, w, "下载更新")
	u.OnDownload = nil
	w.SetScale(1.5)
	u.Busy, u.Status = true, "正在后台下载更新，下载完成后将在退出时安装，不会打断当前远程会话"
	for _, percent := range []int{0, 63, 100} {
		u.Progress = percent
		busyClick("下载更新")
		bar := qualityNode(t, w, ui.RoleProgress, "下载进度")
		if bar.Offscreen || bar.Now != float64(percent)/100 || !w.HasText(fmt.Sprintf("%d%%", percent)) {
			t.Fatalf("progress %d: %+v", percent, bar)
		}
		absentControl(t, w, ui.RoleButton, "立即重启更新")
	}
	for _, label := range []string{"v0.4.5", u.Latest, u.Status, "MyGo UI", "局域网自动发现、访问口令与隐私屏", "OpenGV · 开源远程桌面"} {
		n, ok := w.AccessNamed(label)
		if !ok || n.Offscreen || n.Bounds.X < 240 || n.Bounds.X+n.Bounds.W > 920 || n.Bounds.Y+n.Bounds.H > 680 {
			t.Fatalf("%q not visible: %+v", label, n)
		}
	}
	u.Progress, u.Status = -1, "更新已就绪"
	u.OnRestart = func() { calls = append(calls, "restart") }
	busyClick("立即重启更新")
	absentControl(t, w, ui.RoleProgress, "")
	absentControl(t, w, ui.RoleButton, "下载更新")
	u.Busy = false
	w.refresh()
	clickQuality(t, w, "立即重启更新")
	if !slices.Equal(calls, []string{"check", "download", "restart"}) {
		t.Fatalf("unexpected update actions: %v", calls)
	}
}

func TestSoftwareUpdatesRequireFreshRestartClick(t *testing.T) {
	a := &App{Nav: navAbout, Updates: SoftwareUpdates{
		Progress: -1, OnCheck: func() {}, OnDownload: func() { t.Fatal("stale download") },
	}}
	w := newTestWindow(t, a.View, 920, 680)
	r := qualityNode(t, w, ui.RoleButton, "下载更新").Bounds
	x, y := r.X+r.W/2, r.Y+r.H/2
	w.Press(ui.Point{X: x, Y: y}, 0)
	a.Updates.OnRestart = func() { t.Fatal("releasing the download button restarted the app") }
	w.refresh()
	w.Release(ui.Point{X: x, Y: y})
}

func TestSoftwareUpdateMenu(t *testing.T) {
	checks := 0
	a := &App{Updates: SoftwareUpdates{Progress: -1, OnCheck: func() { checks++ }}}
	w := newTestWindow(t, a.View, 920, 680)
	for _, label := range []string{"检查更新", "查看更新进度", "发现新版本", "更新已就绪"} {
		a.setNav(NavDevices)
		a.Updates.Busy = label == "查看更新进度"
		a.Updates.OnDownload, a.Updates.OnRestart = nil, nil
		if label == "发现新版本" {
			a.Updates.OnDownload = func() { t.Fatal("menu started download") }
		}
		if label == "更新已就绪" {
			a.Updates.OnRestart = func() { t.Fatal("menu restarted application") }
		}
		w.refresh()
		clickQuality(t, w, "主菜单")
		clickQuality(t, w, label)
		if a.Nav != navAbout || checks != 1 {
			t.Fatal(label, checks)
		}
	}
}

func TestSoftwareUpdatesAutomaticAndShortcut(t *testing.T) {
	var requests []bool
	a := &App{OnSettingsChange: func() { t.Fatal("legacy settings callback") }}
	u := &a.Updates
	u.OnCheck = func() { t.Fatal("navigating checked for updates") }
	u.Progress = -1
	u.OnAutomatic = func(v bool) { requests = append(requests, v) }
	w := basicSettingsWindow(t, a, 920, 680, 1.5)
	w.Frame()
	for _, label := range []string{openAdvancedLabel, replayGuideLabel, "查看版本与更新"} {
		n := qualityNode(t, w, ui.RoleButton, label)
		if n.Offscreen || n.Disabled || n.Bounds.H < 32 {
			t.Fatalf("settings action %q unreachable: %+v", label, n)
		}
	}
	clickMediaRect(w, mediaSwitch(t, w, "自动更新", false, false))
	mediaSwitch(t, w, "自动更新", false, false)
	if u.Automatic || !slices.Equal(requests, []bool{true}) {
		t.Fatalf("switch committed before controller: %+v", requests)
	}
	u.Automatic, u.Busy = true, true
	w.refresh()
	mediaSwitch(t, w, "自动更新", true, false)
	clickQuality(t, w, "自动更新")
	u.Automatic = false
	w.refresh()
	clickMediaRect(w, mediaSwitch(t, w, "自动更新", false, true))
	clickQuality(t, w, "查看版本与更新")
	if a.Nav != navAbout || !w.HasText("关于 OpenGV") || !qualityNode(t, w, ui.RoleButton, "检查更新").Disabled {
		t.Fatal("shortcut must reach About during a background update")
	}
	u.Busy, u.OnAutomatic = false, nil
	clickQuality(t, w, "设置")
	absentControl(t, w, ui.RoleSwitch, "自动更新")
	clickQuality(t, w, "查看版本与更新")
	if !slices.Equal(requests, []bool{true, false}) {
		t.Fatalf("automatic requests: %v", requests)
	}
}
