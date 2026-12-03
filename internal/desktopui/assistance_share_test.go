package desktopui

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestPasteAssistanceIsExplicitAndOnlyFillsFields(t *testing.T) {
	a := &App{Nav: navRemote}
	a.Account.Configured, a.Account.Username = true, "fixture"
	var host partnerTestHost
	a.OpenAssistancePartner = host.open
	var calls int
	a.Account.Desktop.OnConnectID = func(id, password string) {
		calls++
		if id != "296942792" || password != "ABCD1234" {
			t.Fatal("connect did not use the explicitly pasted credentials")
		}
	}
	w := ui.NewTester(a.View, 920, 680)
	w.SetClipboard("【OpenGV】请填写伙伴设备\r\n设备ID：296 942 792\r\n设备验证码：ABCD1234\r\n点击链接可直接发起远程协助：https://fixture.invalid/#private")
	w.Frame()
	if a.RemotePartnerID != "" || a.partnerPaste.code != "" || host.opens != 0 || calls != 0 {
		t.Fatal("mount must not consume the clipboard or connect")
	}
	clickQuality(t, w, "粘贴协助信息")
	if a.RemotePartnerID != "296942792" || a.partnerPaste.code != "ABCD1234" || a.partnerPaste.id != a.RemotePartnerID || host.opens != 0 || calls != 0 || len(w.OpenedURLs()) != 0 {
		t.Fatal("explicit paste must only fill the ID and stage the matching code")
	}
	for _, text := range w.Texts() {
		if strings.Contains(text, "ABCD1234") || strings.Contains(text, "#private") {
			t.Fatal("pasted secrets were shown in cleartext")
		}
	}
	clickQuality(t, w, "连接")
	if calls != 0 || host.opens != 1 || host.form.password != "ABCD1234" || a.partnerPaste.code != "" {
		t.Fatal("the home action must open a separate form without connecting")
	}
	if host.view.HasText("ABCD1234") || qualityNode(t, host.view, ui.RoleTextField, "临时验证码或永久密码").Value == "ABCD1234" {
		t.Fatal("pasted code was exposed by the child window")
	}
	clickQuality(t, host.view, "使用密码连接")
	if calls != 1 || host.form.password != "" || a.partnerForm != nil {
		t.Fatal("only an explicit child-window submission may consume the code")
	}
	w.SetClipboard("123 456 780")
	clickQuality(t, w, "粘贴协助信息")
	if a.RemotePartnerID != "123456780" || a.partnerPaste.code != "" || calls != 1 || host.opens != 1 {
		t.Fatal("pasting just an ID must leave the password blank")
	}
}

func TestParseAssistanceShareRejectsUnrelatedClipboard(t *testing.T) {
	for _, text := range []string{
		"", "https://fixture.invalid/#private", "invite\n设备ID：123456789",
		"【OpenGV】x\n设备ID：012345678", "【OpenGV】x\n设备ID：123456789\n设备ID：987654321",
		"【OpenGV】x\n设备ID：123456789\n设备验证码：ABCD12345\n设备验证码：WXYZ5678",
		"【OpenGV】x\n设备ID：123456789\n设备验证码：do-not-use-permanent-password",
		"【OpenGV】x\n设备ID：123456789\n设备验证码：ABCD 123", strings.Repeat("1", 2049),
	} {
		if _, _, ok := parseAssistanceShare(text); ok {
			t.Fatal("accepted ambiguous or unrelated clipboard content")
		}
	}
}

func TestShareDeviceCredentialsFollowReceiver(t *testing.T) {
	a := &App{RemoteAssistEnabled: true, RemoteAssistCode: "lan-only"}
	check := func(wantID, wantCode string) {
		t.Helper()
		id, code := a.ShareDeviceCredentials()
		if id != wantID || code != wantCode {
			t.Fatal("shared credentials did not match the current device-ID receiver")
		}
	}
	check("", "")
	a.Account.Configured = true
	d := &a.Account.Desktop
	d.Guest = GuestDesktopControls{Enabled: true, DeviceID: "123456789", Temporary: "WXYZ5678"}
	check("123456789", "WXYZ5678")
	d.Guest.PasswordBusy = true
	check("123456789", "")
	d.Guest.Enabled = false
	check("", "")
	a.Account.Username = "fixture"
	a.Account.Devices = []AccountDevice{{ID: "987654321", Current: true}}
	d.Mode, d.IDTemporary = AccountReceiveAsk, "ABCD1234"
	check("987654321", "ABCD1234")
	d.Applying = true
	check("", "")
	d.Applying, d.IDPasswordBusy = false, true
	check("987654321", "")
	d.Mode, d.IDPasswordBusy = AccountReceiveOff, false
	check("", "")
}
