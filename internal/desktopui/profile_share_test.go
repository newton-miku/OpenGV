package desktopui

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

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
		w := ui.NewTester(a.View, 920, 680)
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
		w.Frame()
		row, ok = w.AccessByRole(ui.RoleButton, button)
		if !ok || !row.Disabled {
			t.Fatal("identity transition should disable share")
		}
		live = false
		w.Frame()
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
		w := ui.NewTester(p.profileSharing, panelWidth, 400)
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

func TestDeviceProfileNoAnonymousOrUnconfiguredUI(t *testing.T) {
	const button = "同意并共享本机设备信息"
	for _, g := range []GuestDesktopControls{{}, {Enabled: true}, {Enabled: true, Busy: true, DeviceID: "123456789"}, {DeviceID: "123456789"}} {
		a := &App{Nav: navAccount}
		a.Account.Configured = true
		a.Account.Profile.Active = func() bool { return true }
		a.Account.Profile.OnShare = func() { t.Fatal("anonymous collection") }
		a.Account.Desktop.Guest = g
		if w := ui.NewTester(a.View, 920, 680); w.HasText(button) {
			t.Fatal("guest without a live lease offered sharing")
		}
	}
	a := &App{Nav: navAccount}
	a.Account.SetDirectory("fixture", nil)
	a.Account.Profile.Active = func() bool { return true }
	a.Account.Profile.OnShare = func() { t.Fatal("unconfigured collection") }
	if w := ui.NewTester(a.View, 920, 680); w.HasText(button) {
		t.Fatal("unconfigured service offered sharing")
	}
}
