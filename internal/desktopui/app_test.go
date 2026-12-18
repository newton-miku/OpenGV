package desktopui

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestTitleBarWindowControls(t *testing.T) {
	var minimized, closed int
	a := &App{Window: WindowControls{
		Minimize: func() { minimized++ },
		Close:    func() { closed++ },
	}}
	w := newTestWindow(t, a.View, 920, 680)
	for _, label := range []string{"最大化", "还原", "全屏"} {
		if _, ok := w.AccessByRole(ui.RoleButton, label); ok {
			t.Fatalf("fixed main window exposes %q", label)
		}
	}
	if err := w.Click("最小化"); err != nil || minimized != 1 || closed != 0 {
		t.Fatalf("minimize: err=%v, minimized=%d, closed=%d", err, minimized, closed)
	}
	if err := w.Click("关闭"); err != nil || closed != 1 || minimized != 1 {
		t.Fatalf("close: err=%v, minimized=%d, closed=%d", err, minimized, closed)
	}
}

func TestMainMenuQuitIsIndependentOfWindowClose(t *testing.T) {
	var closed, quit int
	a := &App{Window: WindowControls{Close: func() { closed++ }}}
	w := newTestWindow(t, a.View, 920, 680)
	if err := w.Click("主菜单"); err != nil || w.HasText("退出 OpenGV") {
		t.Fatal("demo menu should not expose an unbound quit command", err)
	}
	a.OnQuit = func() { quit++ }
	w.refresh()
	if err := w.Click("退出 OpenGV"); err != nil || quit != 1 || closed != 0 || a.mainMenuOpen {
		t.Fatalf("menu exit: err=%v quit=%d closed=%d open=%v", err, quit, closed, a.mainMenuOpen)
	}
	if err := w.Click("关闭"); err != nil || quit != 1 || closed != 1 {
		t.Fatalf("title bar close: err=%v quit=%d closed=%d", err, quit, closed)
	}
}

func TestAboutUsesOpenGVAndCreditsUILibrary(t *testing.T) {
	a := &App{Version: "0.4.1-beta1"}
	w := newTestWindow(t, a.View, 920, 680)
	for _, label := range []string{"主菜单", "关于"} {
		if err := w.Click(label); err != nil {
			t.Fatalf("open %s: %v", label, err)
		}
	}
	texts := w.Texts()
	for _, want := range []string{"OpenGV 远程", "关于 OpenGV", "OpenGV", "MyGo UI", "v0.4.1-beta1"} {
		if !slices.Contains(texts, want) {
			t.Errorf("missing %q in About: %q", want, texts)
		}
	}
	a.Version = "ci-bdf124"
	w.refresh()
	if !w.HasText("ci-bdf124") || w.HasText("v0.4.1-beta1") {
		t.Fatal("About did not use the build identifier")
	}
	labels := strings.Join(texts, "\n")
	if strings.Count(strings.ToLower(labels), "mygo") != 1 || !strings.Contains(labels, "界面库") {
		t.Fatalf("About must identify MyGo only as the UI library: %q", texts)
	}
}

func TestUnavailableToolUsesProductName(t *testing.T) {
	a := &App{Addr: "192.0.2.9:47000"}
	a.openTool("远程终端")
	if a.ConnectStatus != "远程终端尚未接入 OpenGV" {
		t.Fatalf("unexpected tool status: %q", a.ConnectStatus)
	}
}

func TestBasicSettingsHideUnimplementedOptions(t *testing.T) {
	changes := 0
	a := &App{Nav: navSettings, OnSettingsChange: func() { changes++ }}
	w := newTestWindow(t, a.View, 920, 680)
	for _, name := range []string{"自动更新", "开机自动启动", "代理设置", "客户端锁定"} {
		if _, ok := w.AccessNamed(name); ok || w.HasText(name) {
			t.Fatalf("basic page still offers unimplemented option %q", name)
		}
	}
	if changes != 0 {
		t.Fatal("rendering settings changed them")
	}
}

func TestConnectReportsLaunchState(t *testing.T) {
	a := &App{}
	a.connect()
	if a.ConnectStatus != "请先输入对方地址" {
		t.Fatalf("empty address returned %q", a.ConnectStatus)
	}
	a.Addr, a.AccessPassword = "  127.0.0.1 ", " secret "
	a.OnConnect = func(addr, password string) error {
		if addr != "127.0.0.1" || password != a.AccessPassword {
			t.Fatal("connection callback received incorrect fields")
		}
		return errors.New("进程启动错误")
	}
	a.connect()
	if !strings.Contains(a.ConnectStatus, "启动会话失败") {
		t.Fatalf("launch error was not reported: %q", a.ConnectStatus)
	}
	a.OnConnect = func(_, _ string) error { return nil }
	a.connect()
	if a.ConnectStatus != "已在独立窗口发起连接：127.0.0.1" {
		t.Fatalf("unexpected launch status: %q", a.ConnectStatus)
	}
}

func TestEditingConnectionAddressClearsPreviousPassword(t *testing.T) {
	const oldAddr, newAddr = "192.0.2.20", "192.0.2.21"
	a := &App{Nav: navManual, Addr: oldAddr, AccessPassword: "previous-device", ConnectStatus: "上次连接已发起"}
	var sentAddr, sentPassword string
	a.OnConnect = func(addr, password string) error {
		sentAddr, sentPassword = addr, password
		return nil
	}
	window := newTestWindow(t, a.View, 920, 680)
	if err := window.Click("连接地址"); err != nil {
		t.Fatal(err)
	}
	window.Key(0, ui.KeyEnd)
	window.Type(" ")
	if a.Addr != oldAddr+" " || a.AccessPassword != "previous-device" || a.ConnectStatus == "" {
		t.Fatal("whitespace-only edits reset an unchanged target")
	}
	window.Key(0, ui.KeyBackspace)
	window.Key(0, ui.KeyBackspace)
	window.Type("1")
	if a.Addr != newAddr || a.AccessPassword != "" || a.ConnectStatus != "" {
		t.Fatalf("new target %q retained old connection state", a.Addr)
	}
	window.Key(0, ui.KeyEnter)
	if sentAddr != newAddr || sentPassword != "" {
		t.Fatal("submitting the new address carried the previous target's password")
	}
	if err := window.Click("访问密码"); err != nil {
		t.Fatal(err)
	}
	window.Type("new-device")
	window.Key(0, ui.KeyEnter)
	if sentAddr != newAddr || sentPassword != "new-device" {
		t.Fatal("submitting the new password did not use the edited target")
	}
}

func TestDiscoveredDeviceSelectionSurvivesListChanges(t *testing.T) {
	first := Device{Name: "Workstation", Addr: "192.0.2.2:47000"}
	second := Device{Name: "Workstation", Addr: "192.0.2.3:47000"}
	a := &App{}
	a.SetDiscoveredDevices([]Device{first, second})
	if !a.SelectDevice(second.Addr) || a.Nav != navDevice || a.Addr != second.Addr {
		t.Fatalf("wrong device selected: %q in route %d", a.Addr, a.Nav)
	}
	a.AccessPassword = "password for second"
	second.Res = "3840x2160"
	a.SetDiscoveredDevices([]Device{second, first})
	if a.Addr != second.Addr || a.selected.Res != second.Res || a.AccessPassword != "password for second" {
		t.Fatal("refresh did not retain selected endpoint, metadata and password")
	}
	a.SetDiscoveredDevices([]Device{first})
	calls := 0
	a.OnConnect = func(addr, password string) error {
		calls++
		if addr != second.Addr || password != a.AccessPassword {
			t.Fatal("connection redirected after roster changed")
		}
		return nil
	}
	a.enterDesktop()
	if calls != 0 || !strings.Contains(a.ConnectStatus, "未发现") || a.selected.Addr != second.Addr {
		t.Fatal("offline selection did not remain associated with its own endpoint")
	}
	a.connect()
	if calls != 1 {
		t.Fatal("explicit manual connection should still work")
	}
	if !a.SelectDevice(first.Addr) || a.Addr != first.Addr || a.AccessPassword != "" || a.ConnectStatus != "" {
		t.Fatal("switching endpoints carried credentials or status to another device")
	}
	if a.SelectDevice(second.Addr) || a.Addr != first.Addr {
		t.Fatal("a stale row changed the active endpoint")
	}
}

func TestDeviceToolbarOrderAndMoreMenu(t *testing.T) {
	d := Device{Name: "Workstation", Addr: "192.0.2.2:47000"}
	a := &App{Devs: []Device{d}}
	if !a.SelectDevice(d.Addr) {
		t.Fatal("could not select fixture device")
	}
	w := newTestWindow(t, a.View, 920, 680)
	lastX := float32(-1)
	for _, label := range []string{"文件传输", "观看模式", "终端", "端口映射", "更多功能"} {
		r, ok := w.Find(label)
		if !ok || r.W <= 0 || r.X <= lastX {
			t.Fatalf("toolbar item %q is missing or out of order: %+v", label, r)
		}
		lastX = r.X
	}
	if w.HasText("任务管理器") {
		t.Fatal("task manager should not appear in the device toolbar")
	}
	if err := w.Click("更多功能"); err != nil {
		t.Fatal(err)
	}
	if !a.moreToolsOpen || !w.HasText("更多工具") || w.HasText("连接选项") {
		t.Fatal("toolbar did not open the tools dialog")
	}
	w.Key(0, ui.KeyEscape)
	if a.moreToolsOpen || w.HasText("更多工具") {
		t.Fatal("Escape did not dismiss the tools dialog")
	}
	if err := w.Click("设备选项"); err != nil {
		t.Fatal(err)
	}
	if err := w.Click("连接选项"); err != nil {
		t.Fatal(err)
	}
	if a.Nav != navManual || w.HasText("连接选项") {
		t.Fatal("device header menu did not navigate to the manual form and close")
	}
}

func TestConnectionFormStaysVisibleAfterResize(t *testing.T) {
	d := Device{Name: "Workstation", Addr: "192.0.2.2:47000"}
	for _, tc := range []struct {
		name   string
		device bool
	}{{"device", true}, {"manual", false}} {
		t.Run(tc.name, func(t *testing.T) {
			a := &App{Nav: navManual, Devs: []Device{d}, Addr: d.Addr}
			if tc.device && !a.SelectDevice(d.Addr) {
				t.Fatal("could not select fixture device")
			}
			var calls int
			a.OnConnect = func(addr, password string) error {
				calls++
				if addr != d.Addr || password != "example" {
					t.Fatal("resized form submitted unexpected credentials")
				}
				return nil
			}
			w := newTestWindow(t, a.View, 920, 680)
			w.Resize(800, 520)
			assertControls := func() {
				t.Helper()
				for _, label := range []string{"连接地址", "访问密码", "连接"} {
					r, ok := w.Find(label)
					if !ok || r.W <= 0 || r.H <= 0 || r.X < 0 || r.Y < 48 || r.X+r.W > 800 || r.Y+r.H > 501 {
						t.Fatalf("connection control %q clipped at 800x520: %+v", label, r)
					}
				}
			}
			assertControls()
			if err := w.Click("访问密码"); err != nil {
				t.Fatal(err)
			}
			w.Type("example")
			if err := w.Click("连接"); err != nil {
				t.Fatal(err)
			}
			if calls != 1 || a.ConnectStatus == "" {
				t.Fatalf("visible form submitted %d times with status %q", calls, a.ConnectStatus)
			}
			assertControls()
		})
	}
}

func TestFileTransferToolbarOpensStandalone(t *testing.T) {
	d := Device{Name: "Fixture", Addr: "127.0.0.1:47005"}
	a := &App{Devs: []Device{d}}
	if !a.SelectDevice(d.Addr) {
		t.Fatal("fixture device not selected")
	}
	a.AccessPassword = "  test password  "
	calls := 0
	a.OnFiles = func(string) { t.Error("legacy page invoked with a standalone callback") }
	a.OnFilesWithPassword = func(addr, password string) {
		calls++
		if addr != d.Addr || password != "  test password  " {
			t.Error("standalone callback did not get the selected endpoint and exact password")
		}
	}
	w := newTestWindow(t, a.View, 920, 680)
	if err := w.Click("文件传输"); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || a.Nav != navDevice {
		t.Fatalf("standalone launch calls=%d nav=%d", calls, a.Nav)
	}
}

func TestDeviceCardReflectsEstablishedSession(t *testing.T) {
	first := Device{Name: "Desk A", Addr: "192.0.2.10:47000"}
	second := Device{Name: "Desk B", Addr: "192.0.2.11:47000"}
	a := &App{Devs: []Device{first, second}}
	connected := make(map[string]bool)
	a.HasControlSession = func(addr string) bool { return connected[addr] }
	var started, shown, disconnected []string
	a.OnConnect = func(addr, password string) error { started = append(started, addr); return nil }
	a.OnShowSession = func(addr string) error { shown = append(shown, addr); return nil }
	a.OnDisconnectSession = func(addr string) error {
		disconnected = append(disconnected, addr)
		delete(connected, addr)
		return nil
	}
	a.SelectDevice(first.Addr)
	w := newTestWindow(t, a.View, 920, 680)
	click := func(label string) {
		t.Helper()
		if err := w.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	idle := func() {
		t.Helper()
		if !w.HasText("进入桌面") || w.HasText("已建立远程连接") || w.HasText("控制中") || w.HasText("显示远控窗口") {
			t.Fatal("inactive device shows a connected session")
		}
	}
	idle()
	click("进入桌面")
	idle() // Launch success does not imply that authentication and video succeeded.
	if len(started) != 1 || started[0] != first.Addr {
		t.Fatalf("launches = %v", started)
	}
	connected[first.Addr] = true
	w.refresh()
	if !w.HasText("已建立远程连接") || !w.HasText("控制中") || w.HasText("进入桌面") {
		t.Fatal("established control session does not replace idle UI")
	}
	click("显示远控窗口")
	if len(shown) != 1 || shown[0] != first.Addr || len(started) != 1 {
		t.Fatalf("shows=%v launches=%v", shown, started)
	}
	a.SelectDevice(second.Addr)
	w.refresh()
	idle()
	a.SetDiscoveredDevices([]Device{second})
	a.selected = first // Simulate first expiring from the LAN roster while still selected.
	w.refresh()
	click("显示远控窗口")
	if len(shown) != 2 || shown[1] != first.Addr {
		t.Fatalf("shows = %v", shown)
	}
	click("断开本次远控")
	if len(disconnected) != 1 || disconnected[0] != first.Addr {
		t.Fatalf("disconnects = %v", disconnected)
	}
	idle()
}
