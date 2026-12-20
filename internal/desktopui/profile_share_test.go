package desktopui

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestDeviceProfileNoticeBeforeActions(t *testing.T) {
	for _, tc := range []struct {
		name, action string
		nav          int
		want         []string
	}{
		{"startup", "立即登录", navDevices, []string{"每次登录", "恢复登录"}},
		{"login", "登录", navAccount, []string{"每次登录", "恢复登录"}},
		{"register", "注册新账户", navAccount, []string{"注册成功", "自动登录"}},
		{"reset", "重置密码并登录", navAccount, []string{"重置密码", "自动登录"}},
		{"protocol and guest", "允许他人远程协助", navRemote, []string{"恢复登录", "开启访客接收"}},
		{"security", guestAccessLabel, navSettings, []string{"访客接收"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &App{Nav: tc.nav, SettingsTab: settingsSecurityTab}
			p := &a.Account
			p.Configured, p.Profile.Automatic = true, true
			p.loginName, p.password = "fixture", "test-password"
			p.resetMode, p.resetCode = tc.name == "reset", "123456"
			var action string
			p.OnLogin = func(string, string) { action = "登录" }
			p.OnRegister = func(string, string) { action = "注册新账户" }
			p.OnForgot = func(string) {}
			p.OnReset = func(string, string, string) { action = "重置密码并登录" }
			p.Desktop.Guest.OnSet = func(on bool) {
				if on {
					action = tc.action
				}
			}
			w := newTestWindow(t, a.View, 680, 560)
			w.SetScale(1.25)
			w.Frame()
			var notice string
			for _, s := range w.Texts() {
				if strings.Contains(s, "UUID") {
					notice = s
				}
			}
			for _, key := range append(tc.want, "自动", "上报一次", "管理员", "设备类型", "系统", "版本", "主板", "CPU", "显卡", "物理内存", "一个网卡 MAC", "OpenGV 随机生成的本机 UUID") {
				if !strings.Contains(notice, key) {
					t.Fatalf("missing %q before %s: %q", key, tc.action, notice)
				}
			}
			if strings.Contains(notice, profilePeers) != (tc.nav != navSettings) {
				t.Fatalf("wrong disclosure for account vs guest-only action: %q", notice)
			}
			if action != "" || p.Profile.OnShare != nil || w.HasText("仅在点击时") || w.HasText("仅用于同步") || w.HasText("手动更新设备信息") {
				t.Fatal("rendering started an action or offered a misleading choice")
			}
			n, ok := w.Find(notice)
			b, found := w.Find(tc.action)
			if tc.nav == navSettings {
				// The settings row also has a static caption with this label.
				b = qualityNode(t, w, ui.RoleButton, tc.action).Bounds
			}
			if !ok || !found || n.W <= 0 || n.H <= 0 || n.X < 240 || n.X+n.W > 680 || n.Y < 48 || n.Y+n.H > b.Y+1 || b.Y+b.H > 560 || b.X+b.W > 680 {
				t.Fatalf("notice must fit before the action: notice=%v %s=%v", n, tc.action, b)
			}
			w.ClickAt(b.Center())
			if tc.nav == navDevices {
				if a.Nav != navAccount || action != "" {
					t.Fatal("opening login submitted it")
				}
			} else if action != tc.action {
				t.Fatalf("action = %q, want %q", action, tc.action)
			}
		})
	}
}

func TestDeviceProfileManualConsentUI(t *testing.T) {
	const button = "同意并共享本机设备信息"
	for _, guest := range []bool{false, true} {
		a := &App{Nav: navAccount}
		p := &a.Account
		p.Configured = true
		calls := 0
		live := true
		p.Profile.Active = func() bool { return live }
		p.Profile.OnShare = func() { calls++; p.Profile.Busy = true }
		if guest {
			p.Desktop.Guest = GuestDesktopControls{Enabled: true, DeviceID: "123456789"}
		} else {
			p.SetDirectory("fixture", nil)
		}
		w := newTestWindow(t, a.View, 920, 680)
		all := strings.Join(w.Texts(), " ")
		destination := "当前账户设备"
		if guest {
			destination = "当前访客设备"
		}
		for _, label := range []string{button, "仅在点击时", destination, "管理员", "MAC", "UUID", "不会自动更新"} {
			if !strings.Contains(all, label) {
				t.Fatalf("missing consent information: %s", label)
			}
		}
		if strings.Contains(all, profilePeers) == guest {
			t.Fatalf("manual sharing audience is wrong: %q", all)
		}
		if calls != 0 {
			t.Fatal("rendering collected information")
		}
		if err := w.Click(button); err != nil {
			t.Fatal(err)
		}
		row, ok := w.AccessByRole(ui.RoleButton, button)
		if calls != 1 || !ok || !row.Disabled {
			t.Fatal("not a single explicit share")
		}
		p.Profile.Busy = false
		p.Busy = true
		w.refresh()
		row, ok = w.AccessByRole(ui.RoleButton, button)
		if !ok || !row.Disabled {
			t.Fatal("identity transition should disable share")
		}
		live = false
		w.refresh()
		if w.HasText(button) {
			t.Fatal("expired lease or session still offers sharing")
		}
	}
}

func TestDeviceProfileKeyboardConsentAtCompactWidth(t *testing.T) {
	const label, panelWidth = "同意并共享本机设备信息", 180
	for _, key := range []ui.Key{ui.KeyEnter, ui.KeySpace} {
		p := AccountPage{Configured: true, Username: "fixture"}
		calls := 0
		p.Profile.Active = func() bool { return true }
		p.Profile.OnShare = func() { calls++; p.Profile.Busy = true }
		w := newTestFragment(t, p.profileSharing, panelWidth, 400)
		if r, ok := w.Find(label); !ok || r.W <= 0 || r.H <= 0 || r.X < 0 || r.X+r.W > panelWidth {
			t.Fatalf("share button exceeds compact panel: %+v", r)
		}
		w.Key(0, ui.KeyTab)
		button, ok := w.AccessByRole(ui.RoleButton, label)
		if !ok || !button.Focused || !button.Focusable || button.Disabled || calls != 0 {
			t.Fatalf("Tab should focus without sharing: %+v, calls=%d", button, calls)
		}
		w.Key(0, key)
		button, ok = w.AccessByRole(ui.RoleButton, label)
		if !ok || !button.Disabled || button.Focusable || calls != 1 {
			t.Fatalf("key %v should share once and disable: %+v, calls=%d", key, button, calls)
		}
		w.Key(0, ui.KeyTab)
		w.Key(0, key)
		if calls != 1 {
			t.Fatalf("key %v shared a second time while busy", key)
		}
	}
}

func TestDeviceProfileSharingSwitch(t *testing.T) {
	a := &App{Nav: navAccount}
	p := &a.Account
	p.Configured = true
	p.SetDirectory("fixture", nil)
	live := true
	s := &p.Profile
	s.Automatic, s.Active = true, func() bool { return live }
	s.OnShare = func() { t.Fatal("visibility change triggered a new report") }
	s.Status = "已共享给服务管理员。"
	w := newTestWindow(t, a.View, 680, 560)
	w.SetScale(1.25)
	w.Frame()
	hidden := func() {
		t.Helper()
		if _, ok := w.AccessByRole(ui.RoleSwitch, profileToggle); ok || w.HasText(profileToggle) {
			t.Fatal("identity without a supported account switch can change consent")
		}
	}
	hidden() // old service
	var changes []bool
	s.OnSetShared = func(on bool) {
		changes = append(changes, on)
		s.SharingBusy = true
	}
	s.Busy = true
	w.refresh()
	clickMediaRect(w, mediaSwitch(t, w, profileToggle, false, true))
	s.Busy = false
	w.refresh()
	r := mediaSwitch(t, w, profileToggle, false, false)
	if len(changes) != 0 || r.X < 240 || r.X+r.W > 680 || r.Y < 48 || r.Y+r.H > 560 {
		t.Fatalf("switch clipped or used without consent: %v, %v", r, changes)
	}
	clickMediaRect(w, r)
	clickMediaRect(w, mediaSwitch(t, w, profileToggle, false, true))
	if len(changes) != 1 || !changes[0] {
		t.Fatalf("pending change was not single and explicit: %v", changes)
	}
	s.SharingBusy, s.Shared = false, true // acknowledgement
	p.Busy = true
	w.refresh()
	mediaSwitch(t, w, profileToggle, true, true)
	p.Busy, s.Busy = false, true // withdrawal during a report is allowed
	w.refresh()
	clickMediaRect(w, mediaSwitch(t, w, profileToggle, true, false))
	mediaSwitch(t, w, profileToggle, true, true)
	s.SharingBusy, s.SharingStatus = false, "共享设置未确认，请刷新后重试。"
	w.refresh()
	mediaSwitch(t, w, profileToggle, true, false)
	if len(changes) != 2 || changes[1] || !w.HasText(s.SharingStatus) || !w.HasText(s.Status) {
		t.Fatal("failed withdrawal lost the confirmed state or hid independent feedback")
	}
	live = false
	w.refresh()
	hidden()
	live = true
	p.SetDirectory("", nil)
	w.refresh()
	hidden()
	p.Desktop.Guest = GuestDesktopControls{Enabled: true, DeviceID: "123456789"}
	w.refresh()
	hidden()
	if w.HasText(s.SharingStatus) || !w.HasText("当前访客设备") {
		t.Fatal("guest diagnostics inherited account visibility controls")
	}
}

func TestDeviceProfileSharingKeyboard(t *testing.T) {
	p := AccountPage{Configured: true, Username: "fixture"}
	p.Profile.Active = func() bool { return true }
	p.Profile.OnShare = func() { t.Fatal("wrong action") }
	var calls int
	p.Profile.OnSetShared = func(on bool) {
		if !on {
			t.Fatal("expected enable")
		}
		calls++
		p.Profile.SharingBusy = true
	}
	w := newTestFragment(t, p.profileSharingSwitch, 240, 180)
	w.Key(0, ui.KeyTab)
	if sw, ok := w.AccessByRole(ui.RoleSwitch, profileToggle); !ok || !sw.Focused || calls != 0 {
		t.Fatal("Tab must focus without changing consent")
	}
	w.Key(0, ui.KeySpace)
	w.Key(0, ui.KeySpace)
	mediaSwitch(t, w, profileToggle, false, true)
	if calls != 1 {
		t.Fatal("keyboard change was lost or repeated while pending")
	}
}

func TestDeviceProfileNoAnonymousOrUnconfiguredUI(t *testing.T) {
	const button = "同意并共享本机设备信息"
	for _, g := range []GuestDesktopControls{{}, {Enabled: true}, {Enabled: true, Busy: true, DeviceID: "123456789"}, {DeviceID: "123456789"}} {
		a := &App{Nav: navAccount}
		a.Account.Configured = true
		a.Account.Profile.Active = func() bool { return true }
		a.Account.Profile.OnShare = func() { t.Fatal("anonymous collection") }
		a.Account.Desktop.Guest = g
		if w := newTestWindow(t, a.View, 920, 680); w.HasText(button) {
			t.Fatal("guest without a live lease offered sharing")
		}
	}
	a := &App{Nav: navAccount}
	a.Account.SetDirectory("fixture", nil)
	a.Account.Profile.Active = func() bool { return true }
	a.Account.Profile.OnShare = func() { t.Fatal("unconfigured collection") }
	if w := newTestWindow(t, a.View, 920, 680); w.HasText(button) {
		t.Fatal("unconfigured service offered sharing")
	}
}
