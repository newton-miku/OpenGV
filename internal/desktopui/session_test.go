package desktopui

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func sampleSession() *Session {
	return &Session{
		PeerName:    "Studio-PC",
		DisplayName: "主屏 1",
		Status:      "已连接",
		Conn: SessionConnection{
			DeviceID:   "DEV-42",
			Version:    "0.10.0",
			OS:         "Windows 11",
			Codec:      "H.264",
			Encryption: "AES-256",
			Encrypted:  true,
			Transport:  "UDP",
			IPVersion:  "IPv4",
			ICEPair:    "host / srflx",
		},
		Stats: SessionStats{
			Duration:      "00:12:36",
			FPS:           "60 fps",
			SubmitFPS:     "58.5 fps",
			CoalescedFPS:  "1.5 帧/秒",
			Bitrate:       "18.4 Mbps",
			RTT:           "12 ms",
			FrameInterval: "16.7 ms",
			Loss:          "0.2%",
			Resolution:    "2560x1440",
		},
	}
}

func TestSessionTitleBarHeight(t *testing.T) {
	if SessionTitleBarHeight != 40 {
		t.Fatalf("SessionTitleBarHeight = %v, want 40", SessionTitleBarHeight)
	}
}

func TestSessionShowsHeaderAndStats(t *testing.T) {
	s := sampleSession()
	s.ShowStats = true

	w := newTestWindow(t, s.View, 960, 640)

	for _, want := range []string{"Studio-PC", "主屏 1"} {
		if !w.HasText(want) {
			t.Fatalf("title bar missing %q, got %q", want, w.Texts())
		}
	}
	for _, want := range []string{"连接信息", "控制中心", "最小化", "最大化", "关闭"} {
		if !w.HasText(want) {
			t.Fatalf("title bar missing control %q, got %q", want, w.Texts())
		}
	}

	for _, want := range []string{"00:12:36", "UDP", "60 fps", "18.4 Mbps", "12 ms", "17 ms frm.", "0.2% loss", "2K"} {
		if !w.HasText(want) {
			t.Fatalf("stats layer missing value %q, got %q", want, w.Texts())
		}
	}

	// Without a frame the canvas falls back to the connection status.
	if !w.HasText("已连接") {
		t.Fatalf("status text missing, got %q", w.Texts())
	}
}

func TestSessionStatsReferenceFormatting(t *testing.T) {
	s := sampleSession()
	s.Conn.Transport = "UDP P2P"
	s.Stats.Duration = "01:31:26"
	s.Stats.FPS = "1.0 fps"
	s.Stats.Bitrate = "0.5235 Mbps"
	s.Stats.RTT = "16.4 ms"
	s.Stats.FrameInterval = "16.6 ms"
	s.Stats.Loss = "0.04%"
	s.Stats.Resolution = "2560 × 1440"
	values := s.statFields()
	want := "01:31:26|UDP P2P|1 fps|523.5 Kbps|16 ms|17 ms frm.|0.0% loss|2K"
	if got := strings.Join(values, "|"); got != want {
		t.Fatalf("official statistics formatting = %q, want %q", got, want)
	}
}

func TestSessionStatsHiddenByDefault(t *testing.T) {
	s := sampleSession()
	w := newTestWindow(t, s.View, 960, 640)
	if w.HasText("0.2% loss") {
		t.Fatalf("stats layer rendered while ShowStats is false")
	}
	pixels := w.Image()
	if pixels == nil {
		t.Fatalf("tester produced no image")
	}
}

func TestSessionSignalPanelShowsConnectionInfo(t *testing.T) {
	s := sampleSession()
	w := newTestWindow(t, s.View, 960, 640)

	if w.HasText("设备 ID") {
		t.Fatalf("connection panel rendered before the signal button was pressed")
	}
	if err := w.Click("连接信息"); err != nil {
		t.Fatalf("click signal button: %v", err)
	}
	w.Frame()

	for _, want := range []string{
		"设备 ID", "DEV-42",
		"版本", "0.10.0",
		"系统", "Windows 11",
		"视频信息", "H.264", "被控端编码", "路径未确认", "本机解码", "未检测",
		"加密方式", "AES-256",
		"传输方式", "UDP",
		"IP 版本", "IPv4", "ICE 候选", "host / srflx",
		"实时统计", "解码帧率", "60 fps", "码率", "18.4 Mbps",
		"画面提交帧率", "58.5 fps", "待提交帧替换", "1.5 帧/秒",
	} {
		if !w.HasText(want) {
			t.Fatalf("open panel missing %q, got %q", want, w.Texts())
		}
	}

	// A second press on the anchor dismisses the panel and keeps it closed.
	if err := w.Click("连接信息"); err != nil {
		t.Fatalf("click signal button again: %v", err)
	}
	w.Frame()
	if w.HasText("设备 ID") {
		t.Fatalf("panel stayed open after toggling the anchor")
	}

	// A press outside dismisses it as well.
	if err := w.Click("连接信息"); err != nil {
		t.Fatalf("reopen panel: %v", err)
	}
	w.Frame()
	if !w.HasText("设备 ID") {
		t.Fatalf("panel did not reopen")
	}
	w.ClickAt(ui.Point{X: 10, Y: 600})
	w.Frame()
	if w.HasText("设备 ID") {
		t.Fatalf("panel survived a press outside")
	}
}

func TestSessionConnectionUsesCurrentRoute(t *testing.T) {
	s := sampleSession()
	s.Conn.Transport = "UDP P2P"
	s.Conn.PathEvidence = "IPv4 反射候选直连"
	s.ShowStats = true
	w := newTestWindow(t, s.View, 960, 640)
	click := func(label string) {
		t.Helper()
		if err := w.Click(label); err != nil {
			t.Fatal(err)
		}
		w.Frame()
	}
	copyRoute := func() string {
		t.Helper()
		click("控制中心")
		if err := w.chooseMenuItem("安全", "复制连接信息"); err != nil {
			t.Fatal(err)
		}
		w.Frame()
		return w.Clipboard()
	}
	click("连接信息")
	if !w.HasText("host / srflx") || !w.HasText("IPv4") || !w.HasText("IPv4 反射候选直连") || w.HasText("连接策略") {
		t.Fatalf("initial nominated pair missing: %q", w.Texts())
	}
	s.Conn.Transport, s.Conn.ICEPair, s.Conn.IPVersion, s.Conn.PathEvidence = SessionTransportUnavailable, "", "", ""
	w.refresh()
	if !w.HasText("设备 ID") || !w.HasText("链路暂不可用") || w.HasText("ICE 候选") || w.HasText("IP 版本") || w.HasText("UDP P2P") || w.HasText("路径证据") {
		t.Fatalf("open connection panel retained the previous path: %q", w.Texts())
	}
	if got := s.statFields()[1]; got != "链路暂不可用" {
		t.Fatalf("statistics kept an old route: %q", got)
	}
	if got := copyRoute(); !strings.Contains(got, "传输方式：链路暂不可用") || !strings.Contains(got, "设备 ID：DEV-42") || strings.Contains(got, "ICE 候选") || strings.Contains(got, "IP 版本") || strings.Contains(got, "路径证据") {
		t.Fatalf("copy retained or invented the previous path: %q", got)
	}
	s.Conn.Transport, s.Conn.ICEPair, s.Conn.IPVersion, s.Conn.PathEvidence = "UDP relay", "relay / host", "IPv4", "TURN 中继"
	w.refresh()
	click("连接信息")
	if !w.HasText("relay / host") || !w.HasText("UDP relay") || !w.HasText("TURN 中继") || w.HasText("host / srflx") {
		t.Fatalf("connection panel missed the new path: %q", w.Texts())
	}
	if got := copyRoute(); !strings.Contains(got, "传输方式：UDP relay") || !strings.Contains(got, "ICE 候选：relay / host") || !strings.Contains(got, "IP 版本：IPv4") || !strings.Contains(got, "路径证据：TURN 中继") || strings.Contains(got, "host / srflx") {
		t.Fatalf("copy did not use the new path: %q", got)
	}
}

func TestSessionConnectionAfterDisconnect(t *testing.T) {
	s := sampleSession()
	s.Conn.Transport = "UDP P2P"
	s.Conn.ICEPolicy = "仅直连（禁用 TURN）"
	s.Conn.PathEvidence = "IPv4 反射候选直连"
	s.ShowStats = true
	w := newTestWindow(t, s.View, 960, 640)
	click := func(label string) {
		t.Helper()
		if err := w.Click(label); err != nil {
			t.Fatal(err)
		}
		w.Frame()
	}
	click("连接信息")
	if !w.HasText("仅直连（禁用 TURN）") || !w.HasText("IPv4 反射候选直连") {
		t.Fatalf("policy and selected path must be distinct: %q", w.Texts())
	}
	// The worker may end between statistics samples, leaving the last route
	// in the model. The UI must never present that route as current.
	before := s.Conn
	s.Ended = true
	w.refresh()
	if !w.HasText("链路已断开") || !w.HasText("仅直连（禁用 TURN）") || !w.HasText("DEV-42") {
		t.Fatalf("missing disconnected state or session facts: %q", w.Texts())
	}
	for _, stale := range []string{"UDP P2P", "ICE 候选", "IP 版本", "路径证据"} {
		if w.HasText(stale) {
			t.Fatalf("disconnected panel or stats retained %q: %q", stale, w.Texts())
		}
	}
	if s.statFields()[1] != "链路已断开" || s.Conn != before {
		t.Fatalf("bad disconnect projection: stats=%v underlying=%+v", s.statFields(), s.Conn)
	}
	click("控制中心")
	if err := w.chooseMenuItem("安全", "复制连接信息"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	got := w.Clipboard()
	for _, keep := range []string{"设备 ID：DEV-42", "连接策略：仅直连（禁用 TURN）", "传输方式：链路已断开"} {
		if !strings.Contains(got, keep) {
			t.Fatalf("copy lost %q: %q", keep, got)
		}
	}
	for _, stale := range []string{"UDP P2P", "ICE 候选", "IP 版本", "路径证据", "host / srflx"} {
		if strings.Contains(got, stale) {
			t.Fatalf("copy retained %q after disconnect: %q", stale, got)
		}
	}
}

func TestSessionProtectionBadgeRequiresLocalEvidence(t *testing.T) {
	for _, tt := range []struct {
		method    string
		confirmed bool
		want      string
	}{
		{"", false, "加密状态未确认"},
		{"无", false, "未加密"},
		{"DTLS", false, "加密状态未确认"},
		{"DTLS", true, "已加密"},
	} {
		s := &Session{Conn: SessionConnection{Encryption: tt.method, Encrypted: tt.confirmed}}
		if got, _ := s.protectionBadge(); got != tt.want {
			t.Errorf("protectionBadge(%q, %t) = %q; want %q", tt.method, tt.confirmed, got, tt.want)
		}
	}
}

func TestSessionSignalPanelPlaceholdersForMissingValues(t *testing.T) {
	s := &Session{PeerName: "Peer"}
	w := newTestWindow(t, s.View, 960, 640)

	if err := w.Click("连接信息"); err != nil {
		t.Fatalf("click signal button: %v", err)
	}
	w.Frame()

	dashes := strings.Count(strings.Join(w.Texts(), ","), "—")
	if dashes < 6 {
		t.Fatalf("want at least 6 placeholders for empty connection fields, got %d: %q", dashes, w.Texts())
	}
	for _, label := range []string{"设备 ID", "版本", "系统", "被控端编码", "本机解码", "加密方式", "传输方式"} {
		if !w.HasText(label) {
			t.Fatalf("panel missing row %q, got %q", label, w.Texts())
		}
	}
}

func TestSessionStatsLayerPassesClicksToCanvas(t *testing.T) {
	clicks := 0
	s := sampleSession()
	s.ShowStats = true
	s.OnSurfaceClick = func() { clicks++ }

	w := newTestWindow(t, s.View, 960, 640)

	rect, ok := w.Find("0.2% loss")
	if !ok {
		t.Fatalf("stats layer did not render, texts: %q", w.Texts())
	}
	w.ClickAt(rect.Center())
	if clicks != 1 {
		t.Fatalf("click on stats layer reached the canvas %d times, want 1", clicks)
	}

	w.ClickAt(ui.Point{X: 480, Y: 320})
	if clicks != 2 {
		t.Fatalf("click on the canvas surface counted %d times, want 2", clicks)
	}
}

func TestSessionControlCenterInvokesCallbacks(t *testing.T) {
	s := sampleSession()
	s.Displays = []string{s.DisplayName, "屏幕 2"}
	s.OnSelectDisplay = func(i int) { s.DisplayIndex, s.DisplayName = i, s.Displays[i] }
	s.OnSwitchDisplay = func() { s.OnSelectDisplay((s.DisplayIndex + 1) % len(s.Displays)) }
	var fullscreen, pinned, muted bool
	var disconnected int
	s.OnFullscreen = func() { fullscreen = !fullscreen }
	s.IsFullscreen = func() bool { return fullscreen }
	s.SetAlwaysOnTop = func(v bool) { pinned = v }
	s.IsAlwaysOnTop = func() bool { return pinned }
	s.AudioReady = true
	s.OnAudioMute = func(v bool) { muted = v }
	s.OnDisconnect = func() { disconnected++ }
	w := newTestWindow(t, s.View, 960, 640)
	if len(w.menuLabels()) != 0 {
		t.Fatal("control center started open")
	}
	open := func() {
		t.Helper()
		if err := w.Click("控制中心"); err != nil {
			t.Fatal(err)
		}
		w.Frame()
		full := "全屏"
		if fullscreen {
			full = "退出全屏"
		}
		want := []string{s.DisplayName, "切换下一个屏幕", "-", "分辨率", "画质", "窗口", "声音", "安全", "外设", "电源", "工具", "远控选项", "-", full, "退出远控"}
		if got := w.menuLabels(); strings.Join(got, "|") != strings.Join(want, "|") {
			t.Fatalf("menu order = %q, want %q", got, want)
		}
	}
	choose := func(path ...string) {
		t.Helper()
		open()
		if err := w.chooseMenuItem(path...); err != nil {
			t.Fatalf("choose %q: %v", path, err)
		}
		w.Frame()
		if got := w.menuLabels(); len(got) != 0 {
			t.Fatalf("menu did not close after %q: %q", path, got)
		}
	}
	choose("工具", "显示网络状态")
	if !s.ShowStats || !w.HasText("0.2% loss") {
		t.Fatal("statistics action did not show the layer")
	}
	choose("工具", "显示网络状态")
	if s.ShowStats || w.HasText("0.2% loss") {
		t.Fatal("statistics action did not hide the layer")
	}
	choose("分辨率", "等比填满窗口")
	if s.videoScale != sessionScaleFill || s.videoFit() != ui.Cover {
		t.Fatal("fill action did not change scaling")
	}
	choose("分辨率", "等比适应窗口")
	choose("窗口", "窗口置顶")
	choose("声音", "静音远端声音")
	if s.videoScale != sessionScaleFit || s.videoFit() != ui.Contain || !pinned || !s.AudioMuted || !muted {
		t.Fatalf("local controls: scale=%v pin=%v mute=%v audio=%v", s.videoScale, pinned, s.AudioMuted, muted)
	}
	choose("声音", "静音远端声音")
	choose("窗口", "窗口置顶")
	if pinned || s.AudioMuted || muted {
		t.Fatal("pin and mute did not toggle off")
	}
	choose("安全", "复制连接信息")
	got := w.Clipboard()
	for _, want := range []string{"设备 ID：DEV-42", "传输方式：UDP", "IP 版本：IPv4", "ICE 候选：host / srflx"} {
		if !strings.Contains(got, want) {
			t.Fatalf("copied connection details missing %q: %q", want, got)
		}
	}
	choose("安全", "查看连接信息")
	if !w.HasText("设备 ID") {
		t.Fatal("security entry did not open connection information")
	}
	open() // Opening the control center must dismiss connection information.
	if w.HasText("设备 ID") {
		t.Fatal("connection information still overlays the menu")
	}
	w.Key(0, ui.KeyEscape)
	if len(w.menuLabels()) != 0 {
		t.Fatal("escape did not close control center")
	}
	s.DisplayBusy = true
	w.refresh()
	open()
	if err := w.chooseMenuItem("切换下一个屏幕"); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("pending display action: got %v, want disabled", err)
	}
	w.Key(0, ui.KeyEscape)
	w.Key(ui.Ctrl|ui.Alt, ui.KeyRight)
	if s.DisplayIndex != 0 {
		t.Fatal("shortcut switched displays while a request was pending")
	}
	s.DisplayBusy = false
	w.refresh()
	choose("切换下一个屏幕")
	if s.DisplayIndex != 1 {
		t.Fatalf("next display index = %d", s.DisplayIndex)
	}
	choose("屏幕 2", "主屏 1")
	if s.DisplayIndex != 0 {
		t.Fatalf("selected display index = %d", s.DisplayIndex)
	}
	choose("全屏")
	if !fullscreen {
		t.Fatal("fullscreen callback did not run")
	}
	if w.HasText("控制中心") || w.HasText(s.PeerName) {
		t.Fatal("session title bar still visible in fullscreen")
	}
	w.Key(ui.Ctrl|ui.Alt, ui.KeyF)
	w.Frame()
	if fullscreen || !w.HasText("控制中心") {
		t.Fatal("exit fullscreen callback did not run")
	}
	w.Key(ui.Ctrl|ui.Alt, ui.KeyF)
	w.Key(ui.Ctrl|ui.Alt, ui.KeyRight)
	if !fullscreen || s.DisplayIndex != 1 {
		t.Fatal("session shortcuts did not run the local actions")
	}
	w.Key(ui.Ctrl|ui.Alt, ui.KeyF) // Restore the window before using its title bar.
	w.Frame()
	choose("退出远控")
	if disconnected != 1 {
		t.Fatalf("disconnect callbacks = %d, want 1", disconnected)
	}
}

func TestSessionControlCenterDisablesMissingCapabilities(t *testing.T) {
	s := sampleSession()
	s.ViewOnly = true
	w := newTestWindow(t, s.View, 960, 640)
	if err := w.Click("控制中心"); err != nil {
		t.Fatal(err)
	}
	if w.HasText("切换下一个屏幕") || w.HasText("独立窗口") {
		t.Fatal("single display advertised extra actions")
	}
	for _, p := range [][]string{
		{"画质", "原画"}, {"声音", "静音远端声音"},
		{"外设", "键盘"}, {"外设", "鼠标"}, {"全屏"}, {"退出观看"},
	} {
		if err := w.chooseMenuItem(p...); err == nil || !strings.Contains(err.Error(), "disabled") {
			t.Fatalf("choosing %q: got %v, want disabled", p, err)
		}
	}
	w.ClickAt(ui.Point{X: 10, Y: 600})
	if len(w.menuLabels()) != 0 {
		t.Fatal("outside click did not dismiss menu")
	}
}

func TestSessionWindowControls(t *testing.T) {
	var minimized, closed int
	maxed := false
	s := sampleSession()
	s.Window = WindowControls{
		Minimize:       func() { minimized++ },
		ToggleMaximize: func() { maxed = !maxed },
		IsMaximized:    func() bool { return maxed },
		Close:          func() { closed++ },
	}

	w := newTestWindow(t, s.View, 960, 640)

	if err := w.Click("最小化"); err != nil {
		t.Fatalf("click minimize: %v", err)
	}
	if minimized != 1 {
		t.Fatalf("minimize callback ran %d times, want 1", minimized)
	}

	if err := w.Click("最大化"); err != nil {
		t.Fatalf("click maximize: %v", err)
	}
	w.Frame()
	if !maxed {
		t.Fatalf("maximize callback did not run")
	}
	if !w.HasText("还原") {
		t.Fatalf("maximized window did not offer restore, got %q", w.Texts())
	}
	if err := w.Click("还原"); err != nil {
		t.Fatalf("click restore: %v", err)
	}
	w.Frame()
	if maxed {
		t.Fatalf("restore callback did not run")
	}

	if err := w.Click("关闭"); err != nil {
		t.Fatalf("click close: %v", err)
	}
	if closed != 1 {
		t.Fatalf("close callback ran %d times, want 1", closed)
	}
}

func TestSessionToggleControlBar(t *testing.T) {
	s := sampleSession()
	var disconnected int
	s.OnDisconnect = func() { disconnected++ }
	w := newTestWindow(t, s.View, 960, 640)

	if !w.HasText("控制中心") {
		t.Fatal("control bar is not visible by default")
	}

	// Ctrl+Shift+M hides the bar through the window's own key dispatch.
	w.Key(ui.Ctrl|ui.Shift, ui.KeyM)
	w.Frame()
	if w.HasText("控制中心") {
		t.Fatal("Ctrl+Shift+M did not hide the control bar")
	}

	// The shortcut keeps working while the bar is hidden: it restores it.
	w.Key(ui.Ctrl|ui.Shift, ui.KeyM)
	w.Frame()
	if !w.HasText("控制中心") {
		t.Fatal("Ctrl+Shift+M did not restore the hidden control bar")
	}

	// The public method toggles the same state.
	s.ToggleControlBar()
	w.refresh()
	if w.HasText("控制中心") {
		t.Fatal("ToggleControlBar did not hide the control bar")
	}

	// Ctrl+Q disconnects the session while the bar is hidden.
	w.Key(ui.Ctrl, ui.KeyQ)
	w.Frame()
	if disconnected != 1 {
		t.Fatalf("Ctrl+Q disconnect callbacks = %d, want 1", disconnected)
	}
}
