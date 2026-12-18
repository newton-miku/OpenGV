package desktopui

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// The home switch must serve the device ID it sits next to, so a signed-out
// receiver can be reached without touching LAN assistance or sharing.
func TestHomeSwitchDrivesDeviceIDReceiving(t *testing.T) {
	a := &App{Nav: navRemote}
	a.Account.Configured = true
	lan, shares, rotates := 0, 0, 0
	a.OnSetAssistance = func(bool) { lan++ }
	a.OnCreateWebInvite = func() { shares++ }
	var guest []bool
	g := &a.Account.Desktop.Guest
	g.OnSet = func(on bool) {
		guest = append(guest, on)
		g.Enabled, g.DeviceID, g.Temporary = on, "483927164", "fixture-code"
	}
	g.OnRotateTemporary = func() { rotates++ }
	w := newTestWindow(t, a.View, 920, 680)
	clickQuality(t, w, "允许他人远程协助")
	w.Frame()
	if len(guest) != 1 || !guest[0] || lan != 0 || !w.HasText("483 927 164") || w.HasText("fixture-code") {
		t.Fatal("signed out, the home switch must start device-ID receiving (not LAN) and keep the code masked")
	}
	clickQuality(t, w, "显示验证码")
	if !w.HasText("fixture-code") {
		t.Fatal("the eye must reveal the device-ID code")
	}
	clickQuality(t, w, "刷新验证码")
	if rotates != 1 || w.HasText("fixture-code") {
		t.Fatal("refresh must rotate through the owner and re-mask the code")
	}
	a.SetAssistanceStatus(AssistanceStatus{Enabled: true, Code: "fixture-lan"})
	w.refresh()
	if qualityNode(t, w, ui.RoleButton, "复制并分享").Disabled || w.HasText("fixture-lan") {
		t.Fatal("an idle LAN listener must not block sharing or replace the device-ID code")
	}
	clickQuality(t, w, "允许他人远程协助")
	if len(guest) != 2 || guest[1] || lan != 0 || !a.RemoteAssistEnabled {
		t.Fatal("turning device-ID receiving off must leave LAN assistance alone")
	}

	a.Account.Username = "alice"
	d := &a.Account.Desktop
	var modes []AccountReceiveMode
	d.OnMode = func(m AccountReceiveMode) { modes = append(modes, m); d.Mode = m }
	w.refresh()
	clickQuality(t, w, "允许他人远程协助")
	clickQuality(t, w, "允许他人远程协助")
	if len(modes) != 2 || modes[0] != AccountReceiveTrusted || modes[1] != AccountReceiveOff || len(guest) != 2 {
		t.Fatal("signed in, the home switch must drive the account receiver")
	}
	_, staleEnable := a.localAssistSwitch()
	d.ResumeMode = AccountReceiveAsk
	staleEnable()
	if len(modes) != 2 || d.Mode != AccountReceiveOff {
		t.Fatal("an old switch press must not override a newer confirmation preference")
	}
	w.refresh()
	clickQuality(t, w, "允许他人远程协助")
	if d.Mode != AccountReceiveAsk || !w.HasText("同账号远控 · 逐次确认") {
		t.Fatal("re-enabling must preserve a deliberate ask policy")
	}
	d.Applying, a.Account.Busy = true, true
	w.refresh()
	clickQuality(t, w, "允许他人远程协助")
	if d.Mode != AccountReceiveOff || !qualityNode(t, w, ui.RoleButton, "允许他人远程协助").Disabled {
		t.Fatal("turning off must remain possible while busy, and must not immediately turn back on")
	}
}
