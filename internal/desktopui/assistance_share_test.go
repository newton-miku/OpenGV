package desktopui

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestPasteAssistanceIsExplicitAndOnlyFillsFields(t *testing.T) {
	a := &App{Nav: navRemote}
	a.Account.Configured, a.Account.Username = true, "fixture"
	var calls int
	a.Account.Desktop.OnConnectID = func(id, password string) {
		calls++
		if id != "296942792" || password != "0123456789" {
			t.Fatal("connect did not use the explicitly pasted credentials")
		}
	}
	w := ui.NewTester(a.View, 920, 680)
	w.SetClipboard("【OpenGV】请填写伙伴设备\r\n设备ID：296 942 792\r\n设备验证码：0123456789\r\n点击链接可直接发起远程协助：https://fixture.invalid/#private")
	w.Frame()
	if a.RemotePartnerID != "" || a.partnerPassword != "" || calls != 0 {
		t.Fatal("mount must not consume the clipboard or connect")
	}
	clickQuality(t, w, "粘贴协助信息")
	if a.RemotePartnerID != "296942792" || a.partnerPassword != "0123456789" || calls != 0 || len(w.OpenedURLs()) != 0 {
		t.Fatal("explicit paste must only fill the two fields")
	}
	for _, text := range w.Texts() {
		if strings.Contains(text, "0123456789") || strings.Contains(text, "#private") {
			t.Fatal("pasted secrets were shown in cleartext")
		}
	}
	clickQuality(t, w, "连接")
	if calls != 1 || a.partnerPassword != "" {
		t.Fatal("only a separate connect action may consume the password")
	}
	w.SetClipboard("123 456 780")
	clickQuality(t, w, "粘贴协助信息")
	if a.RemotePartnerID != "123456780" || a.partnerPassword != "" || calls != 1 {
		t.Fatal("pasting just an ID must leave the password blank")
	}
}

func TestParseAssistanceShareRejectsUnrelatedClipboard(t *testing.T) {
	for _, text := range []string{
		"", "https://fixture.invalid/#private", "invite\n设备ID：123456789",
		"【OpenGV】x\n设备ID：012345678", "【OpenGV】x\n设备ID：123456789\n设备ID：987654321",
		"【OpenGV】x\n设备ID：123456789\n设备验证码：1234567890\n设备验证码：0987654321",
		"【OpenGV】x\n设备ID：123456789\n设备验证码：do-not-use-permanent-password",
		"【OpenGV】x\n设备ID：123456789\n设备验证码：12345 6789", strings.Repeat("1", 2049),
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
	d.Guest = GuestDesktopControls{Enabled: true, DeviceID: "123456789", Temporary: "0987654321"}
	check("123456789", "0987654321")
	d.Guest.PasswordBusy = true
	check("123456789", "")
	d.Guest.Enabled = false
	check("", "")
	a.Account.Username = "fixture"
	a.Account.Devices = []AccountDevice{{ID: "987654321", Current: true}}
	d.Mode, d.IDTemporary = AccountReceiveAsk, "0123456789"
	check("987654321", "0123456789")
	d.Applying = true
	check("", "")
	d.Applying, d.IDPasswordBusy = false, true
	check("987654321", "")
	d.Mode, d.IDPasswordBusy = AccountReceiveOff, false
	check("", "")
}
