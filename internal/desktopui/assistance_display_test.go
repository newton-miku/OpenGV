package desktopui

import "testing"

func TestDisplayOnlyGuestIDDoesNotAdvertiseOrShare(t *testing.T) {
	a := &App{Self: Device{ID: "987654321"}}
	a.Account.Configured = true
	d := &a.Account.Desktop
	d.GuestDisplayID = "483927164"
	d.Guest.Temporary = "ABCD5678" // stale value intentionally present while off
	d.ReadTemporaryForShare = func(string) string { t.Fatal("display path read a secret"); return "" }
	checkHidden := func() {
		t.Helper()
		if id, pw := a.ShareDeviceCredentials(); id != "" || pw != "" {
			t.Fatal("display-only identity became shareable")
		}
		if code, rotate := a.localAssistCode(); code != "" || rotate != nil {
			t.Fatal("reading a display identity exposed a verification code")
		}
	}
	for _, busy := range []bool{false, true} {
		d.Guest.Enabled, d.Guest.Busy = busy, busy
		if id := a.DisplayDeviceID(); id != d.GuestDisplayID || a.CurrentDeviceID() != "" {
			t.Fatalf("label and routing ID were conflated: busy=%v label=%q route=%q", busy, id, a.CurrentDeviceID())
		}
		checkHidden()
	}
	d.Guest.Enabled, d.Guest.Busy = false, false
	a.Account.SetDirectory("alice", []AccountDevice{{ID: "116307182", Current: true}})
	if a.DisplayDeviceID() != "116307182" {
		t.Fatal("signed-in device did not take precedence")
	}
	checkHidden()
	a.Account.SetDirectory("alice", nil)
	if a.DisplayDeviceID() != "" {
		t.Fatal("missing account ID unexpectedly fell back to a guest ID")
	}
	a.Account.SetDirectory("", nil)
	a.Account.Configured = false
	if a.DisplayDeviceID() != "" {
		t.Fatal("unconfigured service displayed a historical or randomly generated ID")
	}
}
