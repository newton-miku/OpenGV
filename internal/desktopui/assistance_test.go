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
	w := newTestWindow(t, a.View, 920, 680)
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
	w.ClickAt(b.Bounds.Center())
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
	w := newTestWindow(t, a.View, 920, 780)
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
	w.ClickAt(b.Bounds.Center())
	if len(set) != 1 || set[0] {
		t.Fatal("only the explicit switch may request guest shutdown")
	}
}

func TestSecurityAccountAccessNavigatesWithoutGranting(t *testing.T) {
	a := &App{Nav: navRemote}
	a.Account.Configured = true
	a.Account.OnLogin = func(string, string) { t.Fatal("navigation submitted a login") }
	w := newTestWindow(t, a.View, 680, 560)
	w.SetScale(1.25)
	clickQuality(t, w, "设置")
	clickQuality(t, w, "安全")
	absentControl(t, w, ui.RoleButton, "前往登录") // An installation without account receiving must not offer a dead shortcut.
	a.Account.Desktop.OnMode = func(AccountReceiveMode) { t.Fatal("navigation changed the account receiving policy") }
	w.refresh()
	login := qualityNode(t, w, ui.RoleButton, "前往登录")
	if login.Disabled || login.Offscreen {
		t.Fatal("configured signed-out receiver lost its Security → login route")
	}
	clickQuality(t, w, "前往登录")
	if a.Nav != navAccount || !w.HasText("登录 OpenGV") || !w.HasText("默认允许同账号设备免密远控") {
		t.Fatal("Security login shortcut did not reach the real account page")
	}
	a.Account.SetDirectory("fixture", []AccountDevice{{ID: "483927164", Current: true}})
	a.Account.Desktop.OnRotateIDPassword = func() { t.Fatal("navigation changed an ID password") }
	a.Account.Desktop.Guest.OnSet = func(bool) { t.Fatal("signed-in navigation enabled guest receiving") }
	clickQuality(t, w, "设置")
	clickQuality(t, w, "安全")
	absentControl(t, w, ui.RoleButton, guestAccessLabel)
	control := qualityNode(t, w, ui.RoleButton, accountAccessLabel)
	if control.Disabled || control.Offscreen || !w.HasText("远程接收已关闭") || !w.HasText("手输设备 ID 仍需设备密码或本机确认") {
		t.Fatal("security must expose the signed-in switch and describe the ID boundary")
	}
	manage := qualityNode(t, w, ui.RoleButton, "管理设备密码")
	if manage.Disabled || manage.Offscreen {
		t.Fatal("the signed-in account management link must be reachable on a narrow window")
	}
	clickQuality(t, w, "管理设备密码")
	if a.Nav != navAccount || w.HasText("本机公网接收") || !w.HasText("设备 ID 连接验证") {
		t.Fatal("Security did not reach the signed-in ID credentials")
	}
}

func TestSecurityAccountReceivingModes(t *testing.T) {
	a := &App{Nav: navSettings, SettingsTab: settingsSecurityTab}
	p := &a.Account
	p.Configured = true
	p.SetDirectory("fixture", []AccountDevice{{ID: "483927164", Current: true}})
	d := &p.Desktop
	d.Mode, d.ResumeMode = AccountReceiveTrusted, AccountReceiveTrusted
	var changes []AccountReceiveMode
	d.OnMode = func(m AccountReceiveMode) {
		changes = append(changes, m)
		d.Mode = m
		if m != AccountReceiveOff {
			d.ResumeMode = m
		}
	}
	w := newTestWindow(t, a.View, 680, 560)
	if !w.HasText("同账号远控 · 免密") || !qualityNode(t, w, ui.RoleButton, "同账号免密").Disabled {
		t.Fatal("Security did not show active trusted policy")
	}
	clickQuality(t, w, "逐次确认")
	if len(changes) != 1 || d.Mode != AccountReceiveAsk || !w.HasText("同账号远控 · 逐次确认") {
		t.Fatal("explicit confirmation policy did not reach the receiver")
	}
	stale := p.receiveAction(AccountReceiveTrusted)
	d.Applying, p.Busy = true, true
	w.refresh()
	if !qualityNode(t, w, ui.RoleButton, "同账号免密").Disabled || qualityNode(t, w, ui.RoleButton, accountAccessLabel).Disabled {
		t.Fatal("pending update must block authorization but not shutdown")
	}
	clickQuality(t, w, accountAccessLabel)
	if len(changes) != 2 || d.Mode != AccountReceiveOff {
		t.Fatal("could not cancel reception during an update")
	}
	d.Applying, p.Busy = false, false
	w.refresh()
	clickQuality(t, w, "开启逐次确认")
	p.SetDirectory("", nil)
	p.SetDirectory("fixture", []AccountDevice{{ID: "483927164", Current: true}})
	stale()
	if len(changes) != 3 || d.Mode != AccountReceiveAsk {
		t.Fatal("a previous login's press authorized this one")
	}
	w.refresh()
	clickQuality(t, w, "同账号免密")
	if len(changes) != 4 || d.Mode != AccountReceiveTrusted {
		t.Fatal("could not explicitly restore the trusted directory policy")
	}
	d.Mode, d.ReceiveOnLogin = AccountReceiveOff, true
	d.Status = "测试接收失败"
	w.refresh()
	if !w.HasText(d.Status) || !w.HasText("下次登录仍会尝试开启") {
		t.Fatal("lease failure hid the effective status or the next-login policy")
	}
	clickQuality(t, w, "保持关闭")
	if len(changes) != 5 || changes[4] != AccountReceiveOff {
		t.Fatal("could not explicitly disable future receiving after a lease failure")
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
	a.RemotePartnerID, a.partnerPassword = "204 958 173", "same-account password must not be used"
	a.submitAssist()
	if calls != 0 || !strings.Contains(a.assistStatus, "我的设备") || a.partnerPassword != "" {
		t.Fatalf("same-account ID used assistance: calls=%d status=%q", calls, a.assistStatus)
	}
	a.RemotePartnerID, a.partnerPassword = "999999999", "temporary fixture password"
	a.submitAssist()
	if target != "999999999" || password != "temporary fixture password" || calls != 1 || a.partnerPassword != "" {
		t.Fatal("independent ID did not forward its password once and clear the input")
	}
	a.RemotePartnerID, a.partnerPassword = "116307182", "must clear"
	a.submitAssist()
	if calls != 1 || a.assistStatus == "" || a.partnerPassword != "" {
		t.Fatal("self ID was dialed or left a credential in the input")
	}
	a.Account.SetDirectory("", nil)
	a.RemotePartnerID, a.partnerPassword = "204958173", "must clear"
	a.submitAssist()
	if calls != 1 || !strings.Contains(a.assistStatus, "请先登录") || a.partnerPassword != "" {
		t.Fatal("logged-out ID dial did not explain the login requirement and clear the password")
	}
}

func TestAssistancePanelShowsOneRoutableDeviceID(t *testing.T) {
	const code, addr, devID, guestID = "482715", "192.168.42.20:47000", "116307182", "483927164"
	a := &App{Nav: navRemote, Self: Device{ID: "987654321"}}
	a.OnSetAssistance = func(bool) {}
	a.SetAssistanceStatus(AssistanceStatus{Enabled: true, Address: addr, Code: code})
	check := func(want, absent string) {
		t.Helper()
		w := newTestWindow(t, a.View, 920, 780)
		if !w.HasText(want) || w.HasText("本机局域网地址："+addr) || w.HasText(addr) || w.HasText(code) || w.HasText("987 654 321") || w.HasText(absent) {
			t.Fatal("home did not show exclusively the current routable ID or its unassigned state")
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
	check("暂未分配", formatAssistID(devID))
}

func TestLocalAssistanceConsentAndStop(t *testing.T) {
	const code, addr = "482715", "192.168.42.20:47000"
	a := &App{Nav: navRemote}
	var enabled []bool
	a.OnSetAssistance = func(on bool) { enabled = append(enabled, on) }
	ready := AssistanceStatus{Enabled: true, Address: addr, Code: code}
	a.SetAssistanceStatus(ready)
	w := newTestWindow(t, a.View, 920, 680)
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
	w.refresh()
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
	w.refresh()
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
	w.refresh()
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
	w.refresh()
	if w.HasText("本机被观看中") || a.assistEnding || !a.RemoteAssistEnabled {
		t.Fatal("disconnect left stale UI or turned off the listener")
	}
	active.Session = &AssistanceSession{Peer: "another fixture device", Disconnect: func() { stopped++ }}
	a.SetAssistanceStatus(active)
	w.refresh()
	click("断开所有远控")
	if stopped != 2 || len(enabled) != 0 {
		t.Fatal("overview stop disconnected the wrong scope")
	}
	a.SetAssistanceStatus(ready)
	w.refresh()
	click("设置")
	click("安全")
	switchButton, ok := w.AccessByRole(ui.RoleButton, lanAccessLabel)
	if !ok || switchButton.Disabled {
		t.Fatal("receiver switch is missing or disabled")
	}
	bounds := switchButton.Bounds
	w.ClickAt(bounds.Center())
	if len(enabled) != 1 || enabled[0] || !a.assistBusy {
		t.Fatal("switch did not request receiver shutdown")
	}
	a.SetAssistanceStatus(AssistanceStatus{})
	w.refresh()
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
	a.OnTool = func(_, _ string) error { calls++; return nil }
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
	w := newTestWindow(t, a.View, 920, 680)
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
	w.refresh()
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
	w.refresh()
	if err := w.Click("同意观看"); err != nil {
		t.Fatal(err)
	}
	if accepted != 1 || denied != 1 {
		t.Fatal("approval did not target only the current invitation")
	}
	session := &AssistanceSession{Peer: second.Peer, Public: true, WatchOnly: true, Disconnect: func() { stopped++ }}
	a.SetAccountAssistanceStatus(nil, session, time.Second)
	w.refresh()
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
	w.refresh()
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
