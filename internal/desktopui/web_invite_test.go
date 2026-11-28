package desktopui

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestManualShareOwnsOneActionAndGlobalStatus(t *testing.T) {
	const fixture = "https://example.invalid/#synthetic"
	const retry = "邀请链接已生成，但复制失败。请再点『复制并分享』重试。"
	const copied = "已复制邀请链接，请仅发给预期协助者。"
	a := &App{Nav: navRemote}
	shares, stops, lan := 0, 0, 0
	a.OnCreateWebInvite = func() {
		shares++
		if a.WebInvite.State == "invited" {
			a.WebInvite.Message = copied // Owner re-copied the same invitation.
			return
		}
		a.WebInvite = WebInviteStatus{State: "creating", Stop: func(source WebInviteStop) {
			if source != WebInviteByOwner {
				t.Fatal("incorrect stop source")
			}
			stops++
			a.WebInvite = WebInviteStatus{State: "closed", Message: "你已撤销本次网页邀请。"}
		}}
	}
	a.OnSetAssistance = func(bool) { lan++ }
	w := ui.NewTester(a.View, 920, 680)
	qualityNode(t, w, ui.RoleGroup, "本设备")
	if qualityNode(t, w, ui.RoleButton, "复制并分享").Disabled || !w.HasText("暂未分配") || shares != 0 {
		t.Fatal("a real installation can share explicitly before receiving a device ID; binding must do nothing")
	}
	absentControl(t, w, ui.RoleStatus, "邀请状态")
	for _, label := range []string{"创建网页邀请", "复制邀请链接", lanAccessLabel, guestAccessLabel} {
		absentControl(t, w, ui.RoleButton, label)
	}
	clickQuality(t, w, "复制并分享")
	if shares != 1 || !qualityNode(t, w, ui.RoleButton, "复制并分享").Disabled || !w.HasText(a.WebInvite.caption()) {
		t.Fatal("one click must delegate one share and block repeated clicks while creating")
	}
	a.WebInvite.State, a.WebInvite.URL, a.WebInvite.Message = "invited", fixture, retry
	w.Frame()
	if !w.HasText(retry) || w.HasText(fixture) || w.Clipboard() != "" {
		t.Fatal("copy failure must allow retry without exposing the invitation or copying from the view")
	}
	clickQuality(t, w, "复制并分享")
	if shares != 2 || !w.HasText(copied) || w.HasText(fixture) || w.Clipboard() != "" {
		t.Fatal("manual re-copy must use the same owner callback and report only its safe result")
	}
	clickQuality(t, w, "设置")
	clickQuality(t, w, "安全")
	if b := qualityNode(t, w, ui.RoleButton, lanAccessLabel); b.Disabled || !w.HasText(copied) {
		t.Fatal("Security must keep LAN assistance independent of the live share and preserve its result")
	}
	a.changeAssistance(true)
	if lan != 1 || a.WebInvite.State != "invited" {
		t.Fatal("a live invitation must not block (or be revoked by) the independent LAN listener")
	}
	a.SetAssistanceStatus(AssistanceStatus{Enabled: true, Code: "fixture"})
	clickQuality(t, w, "撤销网页邀请")
	if stops != 1 || !w.HasText(a.WebInvite.Message) {
		t.Fatal("another page lost its scoped revoke action or terminal feedback")
	}
	clickQuality(t, w, "开始协助")
	if !w.HasText(a.WebInvite.Message) || qualityNode(t, w, ui.RoleButton, "复制并分享").Disabled {
		t.Fatal("home lost the transient terminal result or could not start a new invitation")
	}
	clickQuality(t, w, "收起邀请通知")
	absentControl(t, w, ui.RoleStatus, "邀请状态")
	clickQuality(t, w, "设置")
	absentControl(t, w, ui.RoleStatus, "邀请状态")
}

func TestShareBlocksOccupiedPhasesAndRolesWithoutSwitchingThem(t *testing.T) {
	a := &App{Nav: navRemote}
	shares := 0
	a.OnCreateWebInvite = func() { shares++ }
	a.OnSetAssistance = func(bool) {}
	w := ui.NewTester(a.View, 920, 680)
	blocked := func() {
		t.Helper()
		w.Frame()
		b := qualityNode(t, w, ui.RoleButton, "复制并分享")
		if !b.Disabled || b.Description == "" {
			t.Fatal("disabled share action must explain why it is unavailable")
		}
		w.ClickAt(b.Bounds.X+b.Bounds.W/2, b.Bounds.Y+b.Bounds.H/2)
		if shares != 0 || w.Clipboard() != "" {
			t.Fatal("occupied share button must not run the owner callback or write a clipboard")
		}
	}
	for _, state := range []string{"creating", "invited", "preparing", "waiting", "negotiating", "connected", "stopping"} {
		a.WebInvite = WebInviteStatus{State: state} // An invited URL that is no longer available cannot be copied.
		blocked()
	}
	a.WebInvite = WebInviteStatus{}
	a.SetAssistanceStatus(AssistanceStatus{Enabled: true, Code: "fixture"})
	w.Frame()
	if qualityNode(t, w, ui.RoleButton, "复制并分享").Disabled || !a.RemoteAssistEnabled {
		t.Fatal("an idle LAN listener must not block sharing or be switched off")
	}
	a.SetAssistanceStatus(AssistanceStatus{})
	a.AssistDemo = true
	blocked()
	a.AssistDemo, a.OnCreateWebInvite = false, nil
	blocked()
}

func TestWebInviteConsentSourcePriorityAndScopedStop(t *testing.T) {
	a := &App{Nav: navSettings}
	w := ui.NewTester(a.View, 920, 680)
	var denied, allows, stops int
	web := &AssistanceRequest{Peer: "fixture browser", WebInvite: true, Decide: func(yes bool) bool {
		if yes {
			allows++
		} else {
			denied++
		}
		return true
	}}
	lan := &AssistanceRequest{Peer: "fixture LAN", Decide: func(bool) bool { t.Fatal("answered different source"); return false }}
	account := &AssistanceRequest{Peer: "fixture account", Public: true, FilesOnly: true}
	a.SetAssistanceStatus(AssistanceStatus{Enabled: true, Code: "fixture", Request: lan})
	a.SetWebAssistanceStatus(web, nil, 0)
	w.Frame()
	if !w.HasText("网页协助请求") || !w.HasText("同意后，持有本次邀请的人可在浏览器中观看屏幕并操作键鼠。不共享声音、剪贴板或文件。") {
		t.Fatal("approval must describe only web video and keyboard/mouse")
	}
	a.SetAccountAssistanceStatus(account, nil, 0)
	a.answerAssistance(web, true)
	w.Frame()
	if allows != 0 || !w.HasText("同账号文件传输请求") {
		t.Fatal("pending web invite replaced account prompt or stale action granted consent")
	}
	a.SetAccountAssistanceStatus(nil, nil, 0)
	w.Frame()
	w.Key(0, ui.KeyEscape)
	if denied != 1 || allows != 0 {
		t.Fatal("Escape must deny only the original web request")
	}
	a.SetWebAssistanceStatus(nil, nil, 0)
	if a.pendingAssistance() != lan || !a.RemoteAssistEnabled || a.RemoteAssistCode != "fixture" {
		t.Fatal("web cleanup mutated LAN request/credentials")
	}
	web2 := &AssistanceRequest{WebInvite: true, Peer: web.Peer, Decide: web.Decide}
	a.SetWebAssistanceStatus(web2, nil, 0)
	a.answerAssistance(web, true)
	w.Frame()
	accountClick(t, w, "同意网页协助")
	if allows != 1 {
		t.Fatal("only the current web pointer may decide")
	}
	s := &AssistanceSession{Peer: web.Peer, WebInvite: true, Disconnect: func() { stops++ }}
	a.SetWebAssistanceStatus(nil, s, 5*time.Second)
	w.Frame()
	if !a.outboundBlocked() || !w.HasText("网页协助已连接") || !w.HasText("当前有 1 个受邀浏览器可观看并控制此电脑") {
		t.Fatal("live web connection not visible outside its page")
	}
	accountClick(t, w, "收起本机协助状态")
	accountClick(t, w, "结束网页协助")
	a.disconnectAssistance(s)
	if stops != 1 || !a.outboundBlocked() {
		t.Fatal("stop must be once-only, and remain occupied until native release")
	}
	a.SetWebAssistanceStatus(nil, nil, 0)
	if a.outboundBlocked() || a.pendingAssistance() != lan || a.RemoteAssistCode != "fixture" {
		t.Fatal("web release failed to restore independent sources")
	}
}
