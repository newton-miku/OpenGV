package desktopui

import (
	"github.com/egoist/mygo/ui"
	"testing"
)

func TestDevicePasswordSettings(t *testing.T) {
	a := &App{Nav: navAccount}
	a.Account.Configured = true
	a.Account.SetDirectory("alice", []AccountDevice{{ID: "123456789", Name: "This PC", Current: true, Online: true}})
	d := &a.Account.Desktop
	d.OnMode = func(AccountReceiveMode) {}
	d.IDTemporary = "0123456789"
	var rotated int
	var saved []string
	d.OnRotateIDPassword = func() { rotated++ }
	d.OnSetIDPassword = func(s string) { saved = append(saved, s) }
	w := ui.NewTester(a.View, 1040, 980)
	if w.HasText(d.IDTemporary) {
		t.Fatal("temporary password visible by default")
	}
	accountClick(t, w, "显示设备密码")
	if !w.HasText(d.IDTemporary) {
		t.Fatal("reveal did not show temporary password")
	}
	accountClick(t, w, "隐藏设备密码")
	accountClick(t, w, "刷新设备密码")
	if w.HasText(d.IDTemporary) || rotated != 1 {
		t.Fatal("temporary password controls failed")
	}
	accountClick(t, w, "设置永久设备密码（至少 12 字节）")
	w.Type("fixture permanent password")
	accountClick(t, w, "保存设备密码")
	if len(saved) != 1 || saved[0] != "fixture permanent password" || d.idNewPermanent != "" {
		t.Fatal("permanent password submission did not clear the input")
	}
	d.IDPermanent = true
	w.Frame()
	accountClick(t, w, "清除永久密码")
	if len(saved) != 2 || saved[1] != "" {
		t.Fatal("permanent password clear did not reach its handler")
	}
	d.IDPasswordBusy = true
	w.Frame()
	accountClick(t, w, "刷新设备密码")
	accountClick(t, w, "清除永久密码")
	if len(saved) != 2 || rotated != 1 {
		t.Fatal("password mutation ran while another write was pending")
	}
	d.idShowTemporary = true
	d.idNewPermanent = "must clear on logout"
	a.Account.SetDirectory("", nil)
	if d.idShowTemporary || d.idNewPermanent != "" {
		t.Fatal("logout retained password UI state")
	}
}

func TestIDConsentPromptAndInboundOverview(t *testing.T) {
	a := &App{Nav: navRemote}
	var accepted int
	r := &AssistanceRequest{Peer: "External fixture（987654321）", Public: true, ByID: true, Decide: func(allow bool) bool {
		if allow {
			accepted++
		}
		return true
	}}
	a.SetAccountAssistanceStatus(r, nil, 0)
	w := ui.NewTester(a.View, 920, 680)
	if !w.HasText("设备 ID 远控请求") {
		t.Fatal("ID request did not show independent consent prompt")
	}
	accountClick(t, w, "同意协助")
	if accepted != 1 {
		t.Fatal("ID prompt did not accept exactly once")
	}
	a.SetAccountAssistanceStatus(nil, &AssistanceSession{Peer: r.Peer, Public: true, ByID: true, Disconnect: func() {}}, 0)
	w.Frame()
	if !w.HasText("设备 ID 公网连接") || !a.outboundBlocked() {
		t.Fatal("ID session did not publish its source and inbound ownership")
	}
}
