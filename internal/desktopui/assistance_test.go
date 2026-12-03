package desktopui

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestAssistancePageActionsAndSeparateManualRoute(t *testing.T) {
	const code = "48271536"
	d := Device{Name: "Fixture", Addr: "192.0.2.4:47000"}
	a := &App{Devs: []Device{d}, Self: Device{ID: "296942792"}, AssistDemo: true, RemoteAssistEnabled: true,
		RemoteAssistCode: code, AssistRecent: []string{"946981916", "123456789"}}
	a.SelectDevice(d.Addr)
	w := ui.NewTester(a.View, 920, 680)
	click := func(s string) {
		t.Helper()
		if err := w.Click(s); err != nil {
			t.Fatal(err)
		}
	}
	click("开始协助")
	if a.Nav != navRemote || !w.HasText("本机设备 ID") || !w.HasText("暂未分配") || w.HasText("296 942 792") || w.HasText(code) || w.HasText("连接地址") {
		t.Fatal("demo home must not offer a fabricated local identity or expose a code")
	}
	b := qualityNode(t, w, ui.RoleButton, "复制并分享")
	if !b.Disabled {
		t.Fatal("demo share button must not create or copy an invitation")
	}
	w.ClickAt(b.Bounds.X+b.Bounds.W/2, b.Bounds.Y+b.Bounds.H/2)
	if w.Clipboard() != "" {
		t.Fatal("demo share button wrote to the tester clipboard")
	}
	click("删除记录 946981916")
	click("使用设备ID 123456789")
	if a.RemotePartnerID != "123456789" || len(a.AssistRecent) != 1 {
		t.Fatal("history selection or removal failed")
	}
	click("清除记录")
	if a.RemotePartnerID != "123456789" || len(a.AssistRecent) != 0 {
		t.Fatal("clearing history erased the input or left history")
	}
	click("连接")
	if !strings.Contains(a.assistStatus, "寻址尚未接入") {
		t.Fatal("connection UI reported the wrong state")
	}
	click("输入地址连接")
	if a.Nav != navManual || !w.HasText("连接地址") || a.Addr != d.Addr {
		t.Fatal("manual path lost existing address")
	}
	click("开始协助")
	if a.Nav != navRemote || w.HasText("连接地址") {
		t.Fatal("manual page took precedence over explicit sidebar navigation")
	}
}

func TestSignedOutDeviceIDAccessIsManagedOnlyInSecurity(t *testing.T) {
	a := &App{Nav: navRemote}
	a.Account.Configured = true
	var set []bool
	rotates := 0
	g := &a.Account.Desktop.Guest
	*g = GuestDesktopControls{Enabled: true, DeviceID: "483927164", Temporary: "fixture-only",
		OnSet: func(on bool) { set = append(set, on) }, OnRotateTemporary: func() { rotates++ }}
	w := ui.NewTester(a.View, 920, 780)
	if !w.HasText("本机设备 ID") || !w.HasText("483 927 164") || w.HasText(guestAccessLabel) || w.HasText(lanAccessLabel) || w.HasText("刷新临时密码") {
		t.Fatal("home must show the current guest routing ID without access settings")
	}
	clickQuality(t, w, "设置")
	clickQuality(t, w, "安全")
	b := qualityNode(t, w, ui.RoleButton, guestAccessLabel)
	if b.Offscreen || b.Disabled || len(set) != 0 || rotates != 0 || !w.HasText("刷新临时密码") || !w.HasText("保存长期密码") || w.HasText("临时密码："+g.Temporary) {
		t.Fatal("browsing Security must expose one actionable guest switch without granting access or revealing a password")
	}
	clickQuality(t, w, "刷新临时密码")
	clickQuality(t, w, "显示临时密码")
	if rotates != 1 || !w.HasText("临时密码："+g.Temporary) {
		t.Fatal("explicit refresh or temporary-password reveal was lost in Security")
	}
	g.guestNewPermanent = "unsaved-fixture"
	clickQuality(t, w, "常规")
	clickQuality(t, w, "安全")
	if g.guestNewPermanent != "" || g.showTemporary || w.HasText("临时密码："+g.Temporary) {
		t.Fatal("leaving Security must forget an unsaved password and mask any revealed one")
	}
	b = qualityNode(t, w, ui.RoleButton, guestAccessLabel)
	w.ClickAt(b.Bounds.X+b.Bounds.W/2, b.Bounds.Y+b.Bounds.H/2)
	if len(set) != 1 || set[0] {
		t.Fatal("only the explicit switch may request guest shutdown")
	}
}

func TestSecurityAccountAccessNavigatesWithoutGranting(t *testing.T) {
	a := &App{Nav: navRemote}
	a.Account.Configured = true
	a.Account.OnLogin = func(string, string) { t.Fatal("navigation submitted a login") }
	w := ui.NewTester(a.View, 680, 560)
	w.SetScale(1.25)
	clickQuality(t, w, "设置")
	clickQuality(t, w, "安全")
	absentControl(t, w, ui.RoleButton, "前往登录") // An installation without account receiving must not offer a dead shortcut.
	a.Account.Desktop.OnMode = func(AccountReceiveMode) { t.Fatal("navigation changed the account receiving policy") }
	w.Frame()
	login := qualityNode(t, w, ui.RoleButton, "前往登录")
	if login.Disabled || login.Offscreen {
		t.Fatal("configured signed-out receiver lost its Security → login route")
	}
	clickQuality(t, w, "前往登录")
	if a.Nav != navAccount || !w.HasText("登录 OpenGV") {
		t.Fatal("Security login shortcut did not reach the real account page")
	}
	a.Account.SetDirectory("fixture", []AccountDevice{{ID: "483927164", Current: true}})
	a.Account.Desktop.OnRotateIDPassword = func() { t.Fatal("navigation changed an ID password") }
	a.Account.Desktop.Guest.OnSet = func(bool) { t.Fatal("signed-in navigation enabled guest receiving") }
	clickQuality(t, w, "设置")
	clickQuality(t, w, "安全")
	absentControl(t, w, ui.RoleButton, guestAccessLabel)
	manage := qualityNode(t, w, ui.RoleButton, "管理账号接收")
	if manage.Disabled || manage.Offscreen {
		t.Fatal("the signed-in account management link must be reachable on a narrow window")
	}
	clickQuality(t, w, "管理账号接收")
	if a.Nav != navAccount || !w.HasText("本机公网接收：已关闭") || !w.HasText("设备 ID 连接验证") {
		t.Fatal("Security did not reach the existing account policy and signed-in ID credentials")
	}
}

func TestSubmitAssistRoutesOnlyIndependentDeviceID(t *testing.T) {
	a := &App{}
	a.Account.Configured = true
	a.Account.SetDirectory("alice", []AccountDevice{
		{ID: "116307182", Name: "My-Desktop", Current: true, Online: true},
		{ID: "204958173", Name: "My-Laptop", Online: true},
	})
	a.Account.Desktop.OnConnect = func(string) { t.Fatal("manual ID used the directory authorization path") }
	var target, password string
	var calls int
	a.Account.Desktop.OnConnectID = func(id, pw string) { target, password = id, pw; calls++ }
	var host partnerTestHost
	a.OpenAssistancePartner = host.open
	a.pasteAssistance(partnerShare("204 958 173", "ABCD1234"))
	a.submitAssist()
	if calls != 0 || host.opens != 0 || !strings.Contains(a.assistStatus, "我的设备") || a.partnerPaste.code != "" {
		t.Fatalf("same-account ID used assistance: calls=%d opens=%d status=%q", calls, host.opens, a.assistStatus)
	}
	a.pasteAssistance(partnerShare("999 999 999", "ABCD1234"))
	a.submitAssist()
	if calls != 0 || host.opens != 1 || host.form.password != "ABCD1234" || a.partnerPaste.code != "" {
		t.Fatal("opening the independent device form must move, not submit, its pasted code")
	}
	clickQuality(t, host.view, "使用密码连接")
	if target != "999999999" || password != "ABCD1234" || calls != 1 || a.partnerForm != nil || host.form.password != "" {
		t.Fatal("explicit independent ID submission did not forward its password once and clear it")
	}
	a.pasteAssistance(partnerShare("116307182", "EFGH5678"))
	a.submitAssist()
	if calls != 1 || host.opens != 1 || !strings.Contains(a.assistStatus, "本机") || a.partnerPaste.code != "" {
		t.Fatal("self ID was opened, dialed or left a credential in the input")
	}
	a.Account.SetDirectory("", nil)
	a.pasteAssistance(partnerShare("204958173", "EFGH5678"))
	a.submitAssist()
	if calls != 1 || host.opens != 1 || !strings.Contains(a.assistStatus, "请先登录") || a.partnerPaste.code != "" {
		t.Fatal("logged-out dial did not explain the login requirement and discard the password")
	}
}

func TestAssistancePanelShowsOneRoutableDeviceID(t *testing.T) {
	const code, addr, devID, guestID = "482715", "192.168.42.20:47000", "116307182", "483927164"
	a := &App{Nav: navRemote, Self: Device{ID: "987654321"}}
	a.OnSetAssistance = func(bool) {}
	a.SetAssistanceStatus(AssistanceStatus{Enabled: true, Address: addr, Code: code})
	check := func(want, absent string) {
		t.Helper()
		w := ui.NewTester(a.View, 920, 780)
		if !w.HasText(want) || w.HasText("本机局域网地址："+addr) || w.HasText(addr) || w.HasText(code) || w.HasText("987 654 321") || w.HasText(absent) {
			t.Fatal("home did not show only the expected ID or the correct no-record message")
		}
	}
	check("暂未分配", formatAssistID(guestID))
	a.Account.Configured = true
	a.Account.Desktop.Guest = GuestDesktopControls{OnSet: func(bool) {}, Enabled: true, DeviceID: guestID}
	check(formatAssistID(guestID), formatAssistID(devID))
	a.Account.SetDirectory("alice", []AccountDevice{{ID: devID, Name: "本机", Online: true, Current: true}})
	check(formatAssistID(devID), formatAssistID(guestID))
	a.Account.Desktop.Guest = GuestDesktopControls{OnSet: func(bool) {}}
	a.Account.SetDirectory("", nil)
	check("本机暂无号码记录", formatAssistID(devID))
}

func TestLocalAssistanceConsentAndStop(t *testing.T) {
	const code, addr = "482715", "192.168.42.20:47000"
	a := &App{Nav: navRemote}
	var enabled []bool
	a.OnSetAssistance = func(on bool) { enabled = append(enabled, on) }
	ready := AssistanceStatus{Enabled: true, Address: addr, Code: code}
	a.SetAssistanceStatus(ready)
	w := ui.NewTester(a.View, 920, 680)
	click := func(label string) {
		t.Helper()
		if err := w.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	if w.HasText(addr) || w.HasText("本机局域网地址："+addr) || w.HasText(code) || w.HasText(lanAccessLabel) {
		t.Fatal("home exposed local receiver configuration")
	}
	click("设置")
	click("安全")
	if !w.HasText("本机局域网地址："+addr) || w.HasText(code) {
		t.Fatal("Security must show the enabled receiver address but mask the code")
	}
	click("显示验证码")
	if !w.HasText(code) {
		t.Fatal("code did not reveal on demand")
	}

	var denied, allowed int
	first := &AssistanceRequest{Peer: "192.168.42.28:52100", Decide: func(ok bool) bool {
		if ok {
			t.Fatal("dismissing the dialog must never approve")
		}
		denied++
		return true
	}}
	pending := ready
	pending.Request = first
	a.SetAssistanceStatus(pending)
	w.Frame()
	if w.HasText(code) || !w.HasText("同意后，对方可查看屏幕、听取声音并操作键鼠。") {
		t.Fatal("the request must hide the code and state its control permission")
	}
	w.Key(0, ui.KeyEscape)
	if denied != 1 || w.HasText("同意协助") {
		t.Fatal("Escape did not decline exactly once and close the dialog")
	}

	second := &AssistanceRequest{Peer: first.Peer, WatchOnly: true, Decide: func(ok bool) bool {
		if !ok {
			t.Fatal("approval did not reach the current request")
		}
		allowed++
		return true
	}}
	pending.Request = second
	a.SetAssistanceStatus(pending)
	a.answerAssistance(first, true)
	w.Frame()
	if denied != 1 || !w.HasText("同意后，对方仅可观看屏幕和听取声音。") {
		t.Fatal("a stale dialog affected the new request or its watch-only scope")
	}
	click("同意协助")
	if allowed != 1 {
		t.Fatal("the current request was not approved exactly once")
	}
	var stopped int
	active := ready
	active.Elapsed = 32*time.Minute + 51*time.Second
	active.Session = &AssistanceSession{Peer: second.Peer, WatchOnly: true, Disconnect: func() { stopped++ }}
	a.SetAssistanceStatus(active)
	w.Frame()
	if !w.HasText("本机被观看中") || !w.HasText("00:32:51") || !w.HasText("仅观看") || w.HasText("全部设备") {
		t.Fatal("approved watch did not enter the full-width overview")
	}
	click("收起本机协助状态")
	click("全部设备")
	if a.assistExpanded || !a.outboundBlocked() || !w.HasText("本机被观看中") {
		t.Fatal("collapsed state did not retain the active receiver and navigation")
	}
	click("展开本机协助状态")
	click("断开观看")
	a.disconnectAssistance(active.Session)
	if stopped != 1 || !a.assistEnding || len(enabled) != 0 {
		t.Fatal("row stop must end only this session and be one-shot")
	}
	a.SetAssistanceStatus(ready)
	w.Frame()
	if w.HasText("本机被观看中") || a.assistEnding || !a.RemoteAssistEnabled {
		t.Fatal("disconnect left stale UI or turned off the listener")
	}
	active.Session = &AssistanceSession{Peer: "another fixture device", Disconnect: func() { stopped++ }}
	a.SetAssistanceStatus(active)
	w.Frame()
	click("断开所有远控")
	if stopped != 2 || len(enabled) != 0 {
		t.Fatal("overview stop disconnected the wrong scope")
	}
	a.SetAssistanceStatus(ready)
	w.Frame()
	click("设置")
	click("安全")
	switchButton, ok := w.AccessByRole(ui.RoleButton, lanAccessLabel)
	if !ok || switchButton.Disabled {
		t.Fatal("receiver switch is missing or disabled")
	}
	bounds := switchButton.Bounds
	w.ClickAt(bounds.X+bounds.W/2, bounds.Y+bounds.H/2)
	if len(enabled) != 1 || enabled[0] || !a.assistBusy {
		t.Fatal("switch did not request receiver shutdown")
	}
	a.SetAssistanceStatus(AssistanceStatus{})
	w.Frame()
	if w.HasText("本机被控中") || w.HasText(active.Session.Peer) || a.assistBusy {
		t.Fatal("receiver shutdown left a stale session indicator")
	}
}

func TestAssistanceBlocksOutgoingActionsUntilDisconnect(t *testing.T) {
	d := Device{Name: "Fixture", Addr: "192.0.2.4:47000"}
	a := &App{Devs: []Device{d}, RemotePartnerID: "296942792"}
	var calls int
	a.OnConnect = func(_, _ string) error { calls++; return nil }
	a.OnWatch = func(_, _ string) error { calls++; return nil }
	a.OnFilesWithPassword = func(_, _ string) { calls++ }
	a.OnShowSession = func(_ string) error { calls++; return nil }
	a.OnTool = func(_ string) { calls++ }
	a.SelectDevice(d.Addr)
	a.AccessPassword = "outgoing credential"
	a.SetAssistanceStatus(AssistanceStatus{Enabled: true, Session: &AssistanceSession{Peer: "incoming fixture"}})
	if a.AccessPassword != "" || !a.assistExpanded {
		t.Fatal("new inbound session did not clear the credential and open the overview")
	}
	a.assistExpanded = false // collapsing does not release the connection
	a.connect()
	a.enterDesktop()
	a.showSession(d.Addr)
	a.watchDevice()
	a.openFiles()
	a.openTool("终端")
	a.submitAssist()
	if calls != 0 || a.ConnectStatus != outboundLockMessage || a.assistStatus != outboundLockMessage {
		t.Fatal("collapsed inbound session did not block all outgoing actions")
	}
	a.SetAssistanceStatus(AssistanceStatus{Enabled: true})
	if a.ConnectStatus != "" || a.assistStatus != "" {
		t.Fatal("stale outbound lock warning after disconnect")
	}
	a.enterDesktop()
	if calls != 1 {
		t.Fatal("outgoing connections did not recover after disconnect")
	}
}

func TestAccountViewConsentAndStop(t *testing.T) {
	a := &App{}
	w := ui.NewTester(a.View, 920, 680)
	var denied, accepted, stopped int
	newRequest := func() *AssistanceRequest {
		return &AssistanceRequest{Peer: "fixture viewer", Public: true, WatchOnly: true, Decide: func(ok bool) bool {
			if ok {
				accepted++
			} else {
				denied++
			}
			return true
		}}
	}
	first := newRequest()
	a.SetAccountAssistanceStatus(first, nil, 0)
	w.Frame()
	if !w.HasText("同账号观看请求") || !w.HasText("仅共享本机画面，不传声音。对方不能操作键鼠或传输文件。") || w.HasText("同意协助") {
		t.Fatal("public view consent advertised the wrong permissions")
	}
	w.Key(0, ui.KeyEscape)
	if accepted != 0 || denied != 1 {
		t.Fatal("dismissing a view request must decline it")
	}
	second := newRequest()
	a.SetAccountAssistanceStatus(second, nil, 0)
	a.answerAssistance(first, true)
	w.Frame()
	if err := w.Click("同意观看"); err != nil {
		t.Fatal(err)
	}
	if accepted != 1 || denied != 1 {
		t.Fatal("approval did not target only the current invitation")
	}
	session := &AssistanceSession{Peer: second.Peer, Public: true, WatchOnly: true, Disconnect: func() { stopped++ }}
	a.SetAccountAssistanceStatus(nil, session, time.Second)
	w.Frame()
	if !w.HasText("本机被观看中") || w.HasText("本机被控中") {
		t.Fatal("public view indicator lost its scope")
	}
	if err := w.Click("断开观看"); err != nil {
		t.Fatal(err)
	}
	a.disconnectAssistance(session)
	if stopped != 1 || a.RemoteAssistEnabled {
		t.Fatal("stop must close one view session and leave the LAN receiver alone")
	}
	a.SetAccountAssistanceStatus(nil, nil, 0)
	w.Frame()
	if w.HasText("本机被观看中") || a.outboundBlocked() {
		t.Fatal("stale viewing status after stop")
	}
}

func TestAssistID(t *testing.T) {
	for input, want := range map[string]string{"296 942 792": "296942792", " 123456789 ": "123456789", "127.0.0.1": "", "12345678": "", "12345678x": "", "１２３４５６７８９": ""} {
		if got := assistID(input); got != want {
			t.Errorf("assistID(%q)=%q; want %q", input, got, want)
		}
	}
}
