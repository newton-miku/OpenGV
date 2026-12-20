package desktopui

import (
	"errors"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
)

func accountClick(t *testing.T, w *testWindow, label string) {
	t.Helper()
	if err := w.Click(label); err != nil {
		t.Fatal(err)
	}
}

func TestDeviceInfoViaOptionsAndQuickLaunchStaysOnDevice(t *testing.T) {
	a := &App{Nav: navDevice, selected: Device{ID: "116307182", Name: "My-Desktop", Addr: "10.0.0.9:47000", Res: "1920x1080"}}
	w := newTestWindow(t, a.View, 920, 680)
	if w.HasText("设备信息") || !w.HasText("快速启动") {
		t.Fatal("quick launch should follow the toolbar, not an always-open identity card")
	}
	add, ok := w.Find("添加快速启动")
	if !ok || add.W <= 0 || add.H <= 0 {
		t.Fatal("missing quick-launch tile")
	}
	w.ClickAt(add.Center())
	if a.Nav != navDevice || !w.HasText("暂未支持快速启动") {
		t.Fatal("unsupported quick launch sent user to another page or hid the reason")
	}
	accountClick(t, w, "设备选项")
	accountClick(t, w, "设备信息")
	if !w.HasText("116 307 182") || !w.HasText("1920x1080") || !w.HasText("10.0.0.9:47000") {
		t.Fatal("options must retain device ID, resolution and address")
	}
	w.Key(0, ui.KeyEscape)
	if w.HasText("设备信息") || a.Nav != navDevice {
		t.Fatal("closing information must restore the same detail")
	}
}

func TestSidebarShowsAccountGroupForOnlyThisComputer(t *testing.T) {
	a := &App{Nav: navRemote}
	a.Account.Configured = true
	a.Account.SetDirectory("alice", []AccountDevice{{ID: "116307182", Name: "本机样例", Online: true, Current: true}})
	w := newTestWindow(t, a.View, 920, 680)
	if !w.HasText("我的设备") || !w.HasText("暂无其他设备") || w.HasText("本机样例") {
		t.Fatal("single-device account must have a group without a self-connection row")
	}
	a.Account.SetDirectory("", nil)
	w = newTestWindow(t, a.View, 920, 680)
	if slices.Contains(w.Texts(), "我的设备") || slices.Contains(w.Texts(), "暂无其他设备") {
		t.Fatal("account group remained visible after logout")
	}
}

func TestSidebarSeparatesLANAndAccountDevices(t *testing.T) {
	lan := Device{Name: "LAN-PC", Addr: "192.0.2.9:47000"}
	a := &App{Nav: navRemote, Devs: []Device{lan}}
	a.Account.Configured = true
	a.Account.SetDirectory("alice", []AccountDevice{
		{ID: "116307182", Name: "My-Desktop", Online: true, Current: true},
		{ID: "204958173", Name: "My-Laptop", Online: true},
	})
	var target string
	a.Account.Desktop.OnConnect = func(id string) { target = id }
	w := newTestWindow(t, a.View, 920, 680)
	if !w.HasText("局域网设备") || !w.HasText("LAN-PC") {
		t.Fatal("LAN devices must stay inside the LAN group")
	}
	if !w.HasText("我的设备") || w.HasText("My-Desktop · 本机") || w.HasText("My-Desktop") || !w.HasText("My-Laptop") {
		t.Fatal("other account devices must render under My Devices without this computer")
	}
	accountClick(t, w, "My-Laptop")
	if target != "" || a.Nav != navDevice || a.selectedAccountID != "204958173" {
		t.Fatalf("sidebar account row bypassed detail page: target=%q nav=%d", target, a.Nav)
	}
	for _, label := range []string{"文件传输", "观看模式", "终端", "端口映射", "远程控制", "快速启动"} {
		if !w.HasText(label) {
			t.Fatalf("account device detail missing %q: %q", label, w.Texts())
		}
	}
	if w.HasText("连接地址") {
		t.Fatal("account device detail must not require a LAN address")
	}
	accountClick(t, w, "远程控制")
	if target != "204958173" {
		t.Fatalf("detail remote-control action launched %q", target)
	}
}

func TestAllDevicesShowsSelfOnlyOnceIndependentOfSidebar(t *testing.T) {
	self := Device{Name: "This PC", Addr: "192.0.2.1:47000"}
	a := &App{Nav: navRemote, Self: self, Devs: []Device{
		self,
		{Name: "Device with local marker", Addr: "192.0.2.2:47000", Local: true},
		{Name: self.Name, Addr: "192.0.2.3:47000"},
	}}
	a.Account.Configured = true
	a.Account.SetDirectory("alice", []AccountDevice{
		{ID: "123456789", Name: "Local account name", Current: true, Online: true},
		{ID: "987654321", Name: "Account peer", Online: true},
	})
	w := newTestWindow(t, a.View, 920, 680)
	if w.HasText("Local account name") || w.HasText("Device with local marker") {
		t.Fatalf("sidebar displayed the local identity: %q", w.Texts())
	}
	accountClick(t, w, "This PC")
	if a.selected.Addr != "192.0.2.3:47000" {
		t.Fatalf("same-name LAN peer was mistaken for this computer: selected %q", a.selected.Addr)
	}
	a.devicesCollapsed = true
	a.accountDevicesCollapsed = true
	w.refresh()
	accountClick(t, w, "全部设备")
	for _, label := range []string{"Local account name", "本机", "Account peer", "This PC", "局域网设备 1"} {
		if !w.HasText(label) {
			t.Fatalf("all devices is missing %q: %q", label, w.Texts())
		}
	}
	count := 0
	for _, text := range w.Texts() {
		if text == "本机" {
			count++
		}
	}
	if count != 1 || w.HasText("Device with local marker") {
		t.Fatalf("local row was duplicated: %q", w.Texts())
	}
	if _, clickable := w.AccessByRole(ui.RoleButton, "Local account name"); clickable {
		t.Fatal("this computer should not be a remote connection target")
	}
	accountClick(t, w, "Account peer")
	if a.selectedAccountID != "987654321" || a.Nav != navDevice {
		t.Fatal("all-devices account row did not open the selected peer")
	}
}

func TestAllDevicesKeepsSelfAfterSignOutWithoutDiscovery(t *testing.T) {
	a := &App{Nav: navDevices, Self: Device{Name: "Local hostname"}}
	a.Account.Configured = true
	a.Account.SetDirectory("alice", []AccountDevice{{ID: "123456789", Name: "Account name", Current: true}})
	w := newTestWindow(t, a.View, 920, 680)
	if !w.HasText("Account name") || !w.HasText("本机") || !w.HasText("暂未发现局域网设备") {
		t.Fatalf("signed-in local row with empty discovery: %q", w.Texts())
	}
	a.Account.SetDirectory("", nil)
	w.refresh()
	if w.HasText("Account name") || !w.HasText("Local hostname") || !w.HasText("本机") {
		t.Fatalf("signed-out local row with empty discovery: %q", w.Texts())
	}
}

func TestAccountDeviceDetailConnectedState(t *testing.T) {
	a := &App{Nav: navDevice, selectedAccountID: "204958173"}
	a.Account.Configured = true
	a.Account.SetDirectory("alice", []AccountDevice{{ID: "204958173", Name: "My-Laptop", Online: true}})
	a.Account.Desktop.OutgoingID = "204958173"
	cancelled, shown, launched := 0, 0, 0
	var showErr error
	a.Account.Desktop.OnCancel = func() { cancelled++ }
	a.Account.Desktop.OnConnect = func(string) { launched++ }
	a.Account.Desktop.OnShow = func(id string) error {
		if id != "204958173" {
			t.Fatalf("wrong window target: %q", id)
		}
		shown++
		return showErr
	}
	w := newTestWindow(t, a.View, 920, 680)
	if !w.HasText("等待远端画面…") || !w.HasText("暂无桌面预览") || w.HasText("控制中") || w.HasText("已建立远程连接") {
		t.Fatal("starting a window must not imply video or a desktop preview")
	}
	a.enterDesktop()
	if shown != 0 || launched != 0 {
		t.Fatal("waiting session accepted a click")
	}
	a.Account.Desktop.OutgoingPhase = DesktopStreaming
	w.refresh()
	for _, label := range []string{"控制中", "显示远控窗口", "已建立远程连接", "文件传输", "观看模式"} {
		if !w.HasText(label) {
			t.Fatalf("connected account detail missing %q", label)
		}
	}
	showErr = errors.New("Windows 未将会话窗口置于前台")
	accountClick(t, w, "显示远控窗口")
	if shown != 1 || launched != 0 || !w.HasText("显示远控窗口失败："+showErr.Error()) {
		t.Fatal("show failure was hidden or started a new session")
	}
	showErr = nil
	accountClick(t, w, "显示远控窗口")
	if shown != 2 || launched != 0 || a.Account.Desktop.ShowError != "" {
		t.Fatal("retry did not show the existing window")
	}
	accountClick(t, w, "断开本次远控")
	if cancelled != 1 {
		t.Fatal("account detail disconnect did not cancel the public session")
	}
	a.Account.Desktop.OutgoingPhase = DesktopEnded
	w.refresh()
	if !w.HasText("会话已结束") || w.HasText("已建立远程连接") || w.HasText("控制中") {
		t.Fatal("an ended session window must not keep the connection badge")
	}
	a.enterDesktop()
	if shown != 2 || launched != 0 {
		t.Fatal("an ended session was reactivated")
	}
}

func TestAccountLoginNavigationAndSubmission(t *testing.T) {
	a := &App{}
	var user, pw string
	a.Account.Configured = true
	a.Account.OnLogin = func(u, p string) { user, pw = u, p }
	w := newTestWindow(t, a.View, 920, 680)
	accountClick(t, w, "账户")
	if a.Nav != navAccount {
		t.Fatal("account button did not navigate")
	}
	accountClick(t, w, "邮箱")
	w.Type(" alice ")
	accountClick(t, w, "账户密码")
	w.Type("local test password")
	w.Key(0, ui.KeyEnter)
	if user != "alice" || pw != "local test password" || a.Account.password != "" {
		t.Fatal("account form did not submit or clear the masked credential")
	}
}

func TestAccountDesktopReceivePolicyAndDeviceLaunch(t *testing.T) {
	a := &App{Nav: navAccount}
	a.Account.Configured = true
	a.Account.SetDirectory("alice", []AccountDevice{
		{ID: "123456789", Name: "This PC", Current: true, Online: true},
		{ID: "987654321", Name: "Other PC", Online: true},
	})
	var target string
	a.Account.Desktop.Mode = AccountReceiveTrusted
	a.Account.Desktop.OnMode = func(AccountReceiveMode) { t.Fatal("account navigation changed receiving policy") }
	a.Account.Desktop.OnConnect = func(id string) { target = id }
	w := newTestWindow(t, a.View, 920, 680)
	if w.HasText("本机公网接收") || w.HasText("开启同账号免密") || !w.HasText("同账号远控 · 免密") {
		t.Fatal("the account page must show status without the old receiving card")
	}
	absentControl(t, w, ui.RoleButton, "关闭公网接收")
	absentControl(t, w, ui.RoleButton, "逐次确认")
	accountClick(t, w, "公网远控")
	if target != "987654321" {
		t.Fatalf("device launch targeted %q", target)
	}
	a.Account.Desktop.Outgoing = "fixture public window"
	a.Account.Desktop.OnCancel = func() {}
	w.refresh()
	if !w.HasText("fixture public window") || !w.HasText("关闭公网会话窗口") {
		t.Fatal("removing the receiver card also removed the outbound status or cancel action")
	}
	accountClick(t, w, "公网远控")
	if target != "987654321" {
		t.Fatal("a second window replaced the pending session")
	}
	a.Account.Desktop.OnCancel = nil
	a.assistReceiver.Session = &AssistanceSession{}
	w.refresh()
	row, ok := w.AccessByRole(ui.RoleButton, "公网远控")
	if !ok || !row.Disabled {
		t.Fatal("inbound desktop ownership did not disable the outgoing device action")
	}
	a.assistReceiver.Session = nil
	w.refresh()
	accountClick(t, w, "安全设置")
	if a.Nav != navSettings || a.SettingsTab != settingsSecurityTab || !w.HasText(accountAccessLabel) {
		t.Fatal("the account shortcut did not open the receiving settings")
	}
}

func TestAccountDeviceSignOutRequiresConfirmation(t *testing.T) {
	a := &App{Nav: navAccount}
	a.Account.Configured = true
	a.Account.SetDirectory("alice", []AccountDevice{
		{ID: "123456789", Name: "This PC", Current: true, Online: true},
		{ID: "987654321", Name: "Other PC", Online: true},
	})
	var revoked string
	a.Account.OnRemove = func(id string) { revoked = id }
	w := newTestWindow(t, a.View, 920, 680)
	accountClick(t, w, "让设备退出登录")
	if revoked != "" || a.Account.removal == nil || a.Account.removal.peer.id != "987654321" || !w.HasText("强制退出当前账号") {
		t.Fatal("sign-out did not require confirmation for the selected device")
	}
	accountClick(t, w, "取消")
	if revoked != "" || a.Account.removal != nil {
		t.Fatal("cancel left a pending sign-out")
	}
	accountClick(t, w, "让设备退出登录")
	accountClick(t, w, "确认退出")
	if revoked != "987654321" || a.Account.removal != nil {
		t.Fatal("confirmed sign-out did not target the selected other device")
	}
}
