package main

import (
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"opengv/internal/desktopui"
)

type privacyWindowStub struct {
	hide, minimize func()
	invalidated    bool
}

func (w *privacyWindowStub) OnHide(f func()) func()     { w.hide = f; return nil }
func (w *privacyWindowStub) OnMinimize(f func()) func() { w.minimize = f; return nil }
func (w *privacyWindowStub) Invalidate()                { w.invalidated = true }

func TestMainWindowPrivacyOnHideAndMinimize(t *testing.T) {
	for _, event := range []string{"hide", "minimize"} {
		t.Run(event, func(t *testing.T) {
			a := &desktopui.App{}
			a.SetAssistanceStatus(desktopui.AssistanceStatus{Enabled: true, Code: "999333"})
			a.Account.Configured = true
			d := &a.Account.Desktop
			d.Guest = desktopui.GuestDesktopControls{Enabled: true, DeviceID: "123456789", Temporary: "guest-pass",
				OnSet: func(bool) { t.Fatal("toggled receiving") }}
			var window privacyWindowStub
			bindMainWindowPrivacy(&window, a)
			mask := window.hide
			if event == "minimize" {
				mask = window.minimize
			}
			if mask == nil {
				t.Fatal("missing privacy handler")
			}
			w := ui.NewTester(a.View, 920, 680)
			click := func(label string) {
				t.Helper()
				if err := w.Click(label); err != nil {
					t.Fatal(err)
				}
			}
			check := func(button, code string) {
				t.Helper()
				click(button)
				if !w.HasText(code) {
					t.Fatal("explicit reveal failed")
				}
				window.invalidated = false
				mask()
				w.Frame()
				if !window.invalidated || w.HasText(code) {
					t.Fatal("wake would retain a revealed code")
				}
				click(button)
				if !w.HasText(code) {
					t.Fatal("mask changed the actual credential")
				}
			}
			check("显示验证码", "guest-pass")
			click("设置")
			click("安全")
			check("显示验证码", "999333")
			check("显示临时密码", "guest-pass")
			a.Account.SetDirectory("fixture", []desktopui.AccountDevice{{Current: true, ID: "987654321"}})
			d.IDTemporary = "account-pass"
			d.OnMode = func(desktopui.AccountReceiveMode) { t.Fatal("changed policy") }
			d.OnRotateIDPassword = func() { t.Fatal("rotated") }
			click("账户")
			check("显示设备密码", "account-pass")
		})
	}
}

type trayBoundsStub struct{ rect mygo.Rectangle }

func (i *trayBoundsStub) Bounds() mygo.Rectangle { return i.rect }
func (i *trayBoundsStub) Destroy()               {}

type trayStatusStub struct {
	trayBoundsStub
	registered bool
}

func (i *trayStatusStub) OpenGVTrayRegistered() bool { return i.registered }

func TestResidentTrayCloseWithoutIcon(t *testing.T) {
	var absent *residentTray
	if absent.closeAction() != closeNormally || (&residentTray{}).closeAction() != closeNormally {
		t.Fatal("synchronous failure must allow an ordinary close")
	}
	plain := &trayBoundsStub{}
	resident := &residentTray{tray: plain}
	for _, rect := range []mygo.Rectangle{{}, {Width: 16}, {Height: 16}} {
		plain.rect = rect
		if resident.closeAction() != minimizeToTaskbar {
			t.Fatal("an unverified icon cannot be the only way back")
		}
	}
	plain.rect = mygo.Rectangle{X: -16, Width: 16, Height: 16}
	if resident.closeAction() != hideToTray {
		t.Fatal("an icon on a secondary monitor is valid")
	}
}

func TestResidentTrayRegistrationChanges(t *testing.T) {
	icon := &trayStatusStub{}
	resident := &residentTray{tray: icon}
	for _, registered := range []bool{false, true, false, true} {
		icon.registered = registered
		// The collapsed overflow has no bounds. A stale rectangle alone
		// must not override a more recent refusal after Explorer restarts.
		icon.rect = mygo.Rectangle{}
		expect := hideToTray
		if !registered {
			icon.rect = mygo.Rectangle{Width: 16, Height: 16}
			expect = minimizeToTaskbar
		}
		if resident.closeAction() != expect {
			t.Fatalf("registration=%v, expected action %d", registered, expect)
		}
		resident.quitting = true
		if resident.closeAction() != closeNormally {
			t.Fatal("explicit quit must not be intercepted")
		}
		resident.quitting = false
	}
}
