package main

import (
	"context"
	"os"
	"testing"
	"time"

	"opengv/internal/account"
	"opengv/internal/accountsession"
	"opengv/internal/desktopui"
)

func TestAccountReceivePreferences(t *testing.T) {
	dir := t.TempDir()
	path := accountReceivePath(dir, "broker", "fixture", "123456789")
	check := func(path string, wantEnabled bool, wantMode desktopui.AccountReceiveMode) {
		t.Helper()
		on, mode, err := loadAccountReceive(path)
		if err != nil || on != wantEnabled || mode != wantMode {
			t.Fatalf("receiving enabled=%v mode=%v err=%v", on, mode, err)
		}
	}
	check(path, true, desktopui.AccountReceiveTrusted)
	for _, mode := range []desktopui.AccountReceiveMode{desktopui.AccountReceiveTrusted, desktopui.AccountReceiveAsk} {
		for _, enabled := range []bool{true, false} {
			if err := saveAccountReceive(path, enabled, mode); err != nil {
				t.Fatal(err)
			}
			check(path, enabled, mode)
		}
	}
	check(accountReceivePath(dir, "other", "fixture", "123456789"), true, desktopui.AccountReceiveTrusted)
	check(accountReceivePath(dir, "broker", "other", "123456789"), true, desktopui.AccountReceiveTrusted)
	check(accountReceivePath(dir, "broker", "fixture", "987654321"), true, desktopui.AccountReceiveTrusted)
	for _, value := range []string{"", "unknown", "trusted-with-extra-data"} {
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
		if on, mode, err := loadAccountReceive(path); err == nil || on || mode != desktopui.AccountReceiveAsk {
			t.Fatal("an unreadable preference must leave reception off and resume conservatively")
		}
	}
}

func TestAccountReceiveDirectoryAuthority(t *testing.T) {
	t.Setenv("OGV_DESKTOP_TEST_SERVER", "")
	for _, independent := range []bool{true, false} {
		_, api, sender, receiver, _ := setupDesktopFixture(t, independent)
		r := desktopReceiver{api: api, login: desktopLogin{receiver.Token, receiver.Snapshot.DeviceID}, username: receiver.Snapshot.Username, mode: account.DesktopTrusted}
		v := account.DesktopInvitation{Mode: account.DesktopTrusted, Access: account.DesktopDirectory,
			ViewInvitation: account.ViewInvitation{
				ID:     account.NewSecret(),
				Viewer: account.ViewDevice{ID: sender.Snapshot.DeviceID}, Receiver: account.ViewDevice{ID: receiver.Snapshot.DeviceID},
				State: account.ViewPending, ExpiresAt: time.Now().Add(time.Minute),
			}}
		if r.trustedDirectoryInvite(t.Context(), v) == independent {
			t.Fatalf("trusted admission disagrees with authenticated directory, independent=%v", independent)
		}
		if independent {
			continue
		}
		expired := v
		expired.ExpiresAt = time.Now().Add(-time.Second)
		if r.trustedDirectoryInvite(t.Context(), expired) {
			t.Fatal("an expired invitation inherited directory consent")
		}
		r.username = "different-account"
		if r.trustedDirectoryInvite(t.Context(), v) {
			t.Fatal("the receiving login did not match the authenticated account")
		}
		r.username = receiver.Snapshot.Username
		for _, access := range []account.DesktopAccess{account.DesktopIDAsk, account.DesktopIDPassword} {
			id := v
			id.Access = access
			if r.trustedDirectoryInvite(t.Context(), id) {
				t.Fatal("a device ID route inherited directory consent")
			}
		}
		r.guest = true
		if r.trustedDirectoryInvite(t.Context(), v) {
			t.Fatal("guest inherited directory consent")
		}
		r.guest = false
		r.login.token = account.NewSecret()
		if r.trustedDirectoryInvite(t.Context(), v) {
			t.Fatal("an unauthenticated token was enough to trust an invitation")
		}
		r.login.token = receiver.Token
		if err := api.RemoveDevice(t.Context(), receiver.Token, sender.Snapshot.DeviceID); err != nil {
			t.Fatal(err)
		}
		if r.trustedDirectoryInvite(t.Context(), v) {
			t.Fatal("a removed directory device was still trusted")
		}
	}
}

func TestAccountReceiveStopAndRelogin(t *testing.T) {
	isolateGuestDisplayConfig(t)
	t.Setenv("OGV_DESKTOP_TEST_SERVER", "")
	_, api, _, login, _ := setupDesktopAppFixture(t)
	q := make(fixtureUIQueue, 32)
	app := &desktopui.App{}
	ctx, cancel := context.WithCancel(t.Context())
	d := &accountDesktopController{ctx: ctx, app: app, api: api, update: q.post, ice: desktopICE{LoopbackOnly: true}}
	c := &accountController{ctx: ctx, api: api, page: &app.Account, update: q.post, desktop: d}
	defer func() { cancel(); d.workers.Wait() }()
	c.bind()
	d.bind()
	v := &app.Account.Desktop
	signIn := func() { c.useAccount(login.Token, login.ExpiresAt, login.Snapshot) }
	signIn()
	if !v.Applying || v.Mode != desktopui.AccountReceiveTrusted {
		t.Fatal("authenticated first login did not start the trusted directory receiver")
	}
	app.Account.Busy = true
	v.OnMode(desktopui.AccountReceiveOff)
	app.Account.Busy = false
	q.until(t, func() bool { return d.receiver == nil })
	c.clearSession("")
	signIn()
	if v.Mode != desktopui.AccountReceiveOff || v.ReceiveOnLogin || d.receiver != nil {
		t.Fatal("stopping a pending login was lost on re-login")
	}
	v.OnMode(desktopui.AccountReceiveAsk)
	q.until(t, func() bool { return !v.Applying })
	if v.Mode != desktopui.AccountReceiveAsk {
		t.Fatal("explicit ask lease failed")
	}
	c.clearSession("")
	signIn() // A sign-out cleanup may still be queued.
	q.until(t, func() bool { return !v.Applying })
	if v.Mode != desktopui.AccountReceiveAsk || d.receiver == nil {
		t.Fatal("a sign-out or late callback overwrote the explicit ask policy")
	}
	// Simulate a transient write failure, then expose the previous file again.
	path := d.receivePath
	if err := os.Rename(path, path+".before"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	v.OnMode(desktopui.AccountReceiveOff)
	q.until(t, func() bool { return d.receiver == nil })
	if v.Mode != desktopui.AccountReceiveOff || v.ReceiveNotice == "" {
		t.Fatal("a failed preference write blocked shutdown or silently claimed persistence")
	}
	c.clearSession("")
	if err := os.Rename(path, path+".blocker"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".before", path); err != nil {
		t.Fatal(err)
	}
	signIn()
	if d.receiver != nil || v.ReceiveOnLogin || v.Mode != desktopui.AccountReceiveOff || v.ReceiveNotice == "" {
		t.Fatal("a stale record overrode a failed shutdown write on re-login")
	}
	v.OnMode(desktopui.AccountReceiveOff)
	if v.ReceiveNotice != "" {
		t.Fatal("retry did not save the explicit shutdown")
	}
	c.clearSession("")
	if err := os.WriteFile(path, []byte("damaged"), 0600); err != nil {
		t.Fatal(err)
	}
	signIn()
	if d.receiver != nil || v.Mode != desktopui.AccountReceiveOff || v.ReceiveOnLogin ||
		v.ResumeMode != desktopui.AccountReceiveAsk || v.ReceiveNotice == "" {
		t.Fatal("a damaged record did not disable receiving with a visible warning")
	}
	v.OnMode(desktopui.AccountReceiveOff)
	c.clearSession("")
	signIn()
	if d.receiver != nil || v.ReceiveNotice != "" || v.ReceiveOnLogin || v.ResumeMode != desktopui.AccountReceiveAsk {
		t.Fatal("confirming off did not repair the damaged preference")
	}
}

type receiveFixtureVault struct {
	accountVault
	record  accountsession.Record
	cleared bool
}

func (v *receiveFixtureVault) Load() (accountsession.Record, error) { return v.record, nil }
func (v *receiveFixtureVault) Clear() error                         { v.cleared = true; return nil }

func TestAccountReceiveRestoreNeedsVerifiedIdentity(t *testing.T) {
	isolateGuestDisplayConfig(t)
	t.Setenv("OGV_DESKTOP_TEST_SERVER", "")
	_, api, other, login, _ := setupDesktopAppFixture(t)
	for _, field := range []string{"username", "device", "expiry", "revoked"} {
		t.Run(field, func(t *testing.T) {
			vault := &receiveFixtureVault{record: accountsession.Record{Username: login.Snapshot.Username, DeviceID: login.Snapshot.DeviceID, Token: login.Token, ExpiresAt: login.ExpiresAt}}
			switch field {
			case "username":
				vault.record.Username = "another-account"
			case "device":
				vault.record.DeviceID = other.Snapshot.DeviceID
			case "expiry":
				vault.record.ExpiresAt = time.Now().Add(-time.Second)
			case "revoked":
				vault.record.Token = account.NewSecret()
			}
			app := &desktopui.App{}
			q := make(fixtureUIQueue, 16)
			ctx, cancel := context.WithCancel(t.Context())
			d := &accountDesktopController{ctx: ctx, app: app, api: api, update: q.post}
			c := &accountController{ctx: ctx, api: api, page: &app.Account, update: q.post, vault: vault, desktop: d}
			defer func() { cancel(); c.authWorkers.Wait(); d.workers.Wait() }()
			c.bind()
			d.bind()
			c.restoreAccount()
			q.until(t, func() bool { return c.cancelRestore == nil })
			if !vault.cleared || app.Account.Username != "" || d.login.token != "" || d.receiver != nil ||
				app.Account.Desktop.Mode != desktopui.AccountReceiveOff || app.Account.Desktop.Guest.Enabled {
				t.Fatal("unverified saved identity could enable receiving")
			}
		})
	}
}
