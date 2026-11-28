package main

import (
	"context"
	"opengv/internal/desktopui"
	"testing"
	"time"
)

func TestDesktopPasswordUpdateAcrossLogin(t *testing.T) {
	profile := t.TempDir()
	t.Setenv("APPDATA", profile)
	t.Setenv("XDG_CONFIG_HOME", profile)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	callbacks := make(chan func(), 4)
	d := accountDesktopController{ctx: ctx, app: &desktopui.App{}, update: func(f func()) { callbacks <- f }}
	d.signIn("first login", "123456789")
	if d.passwords == nil {
		t.Fatal(d.app.Account.Desktop.IDPasswordStatus)
	}
	p := d.passwords
	oldCode := p.Temporary()
	d.setIDPassword("fixture permanent phrase")
	if !d.passwordBusy || d.passwordPending != p {
		t.Fatal("password worker was not tracked")
	}
	var apply func()
	select {
	case apply = <-callbacks:
	case <-time.After(5 * time.Second):
		t.Fatal("password worker did not finish")
	}
	d.signOut()
	d.signIn("replacement login", "123456789")
	if d.passwords != p || !d.app.Account.Desktop.IDPasswordBusy || p.Temporary() == oldCode {
		t.Fatal("same-device relogin did not reuse the pending store and rotate its temporary code")
	}
	apply()
	if d.passwordBusy || d.passwordPending != nil || d.app.Account.Desktop.IDPasswordBusy || !d.app.Account.Desktop.IDPermanent {
		t.Fatal("completed password write did not update replacement login")
	}
	d.setIDPassword("another fixture permanent phrase")
	select {
	case apply = <-callbacks:
	case <-time.After(5 * time.Second):
		t.Fatal("second password worker did not finish")
	}
	d.signOut()
	d.signIn("different device", "987654321")
	d.app.Account.Desktop.IDPasswordStatus = "new login state"
	apply()
	if d.passwordBusy || d.app.Account.Desktop.IDPermanent || d.app.Account.Desktop.IDPasswordStatus != "new login state" {
		t.Fatal("old password callback changed a different device")
	}
	d.workers.Wait()
}

func TestShareUsesLiveVerifierBetweenReceiverTicks(t *testing.T) {
	const id = "123456789"
	a := &desktopui.App{}
	a.Account.Configured = true
	d := &accountDesktopController{app: a, receiver: &desktopModeRun{}}
	d.bind()
	store := newTemporaryIDPasswords()
	d.guestStore = store
	g := &a.Account.Desktop.Guest
	g.Enabled, g.DeviceID, g.Temporary = true, id, store.Temporary()
	// The display snapshot has not caught up to consumption or expiry.
	g.Temporary = "stale-display-only"
	at := store.expires
	store.now = func() time.Time { return at }
	gotID, got := a.ShareDeviceCredentials()
	if gotID != id || len(got) != 10 || got != store.Temporary() || got != g.Temporary {
		t.Fatal("copy must read the currently valid guest verifier")
	}
	g.Enabled = false
	a.Account.Username = "fixture"
	a.Account.Devices = []desktopui.AccountDevice{{Current: true, ID: id}}
	a.Account.Desktop.Mode, a.Account.Desktop.IDTemporary = desktopui.AccountReceiveAsk, "stale-login"
	d.login = desktopLogin{deviceID: id, token: "fixture"}
	d.passwords = newTemporaryIDPasswords()
	gotID, got = a.ShareDeviceCredentials()
	if gotID != id || got != d.passwords.Temporary() || got != a.Account.Desktop.IDTemporary {
		t.Fatal("copy must read the currently valid account verifier")
	}
	d.login.deviceID = "987654321"
	if _, got := a.ShareDeviceCredentials(); got != "" {
		t.Fatal("must not share a verifier scoped to a different receiver")
	}
}
