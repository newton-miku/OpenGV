package main

import (
	"context"
	"errors"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"opengv/internal/account"
	"opengv/internal/desktopui"
)

// Keep the same origin while closing and reopening the actual account
// database. The lock also excludes heartbeat requests during replacement.
func TestRememberedAccountAndGuestAfterBrokerRestart(t *testing.T) {
	config := t.TempDir()
	t.Setenv("APPDATA", config)
	t.Setenv("LOCALAPPDATA", config)
	dir := t.TempDir()
	open := func() *account.Server {
		t.Helper()
		s, err := account.OpenServer(dir)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.EnableGuestDesktop(); err != nil {
			_ = s.Close()
			t.Fatal(err)
		}
		return s
	}
	db := open()
	defer func() { _ = db.Close() }()
	var mu sync.RWMutex
	var writes atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.RLock()
		defer mu.RUnlock()
		if r.Method != http.MethodGet {
			writes.Add(1)
		}
		db.ServeHTTP(w, r)
	}))
	defer srv.Close()
	restart := func() {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		db = open()
	}
	api, err := account.NewClient(srv.URL, true)
	if err != nil {
		t.Fatal(err)
	}
	const user = "restart-fixture"
	password := account.NewSecret()
	if err := db.AddUser(user, password); err != nil {
		t.Fatal(err)
	}

	newClient := func(useDesktop bool) (*accountController, func(string, func() bool), func()) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		updates := make(chan func(), 16)
		post := func(f func()) {
			select {
			case updates <- f:
			case <-ctx.Done():
			}
		}
		app := &desktopui.App{}
		c := &accountController{ctx: ctx, api: api, page: &app.Account, update: post, vault: openAccountVault(srv.URL),
			installation: loadAccountInstallation, deviceName: "Restart fixture PC"}
		c.profile = &deviceProfileShare{page: c.page, post: post, api: api}
		if c.vault == nil {
			cancel()
			t.Fatal("no Windows credential store")
		}
		c.bind()
		var desktop *accountDesktopController
		if useDesktop {
			desktop = &accountDesktopController{ctx: ctx, app: app, api: api, update: post, profile: c.profile}
			c.desktop = desktop
			desktop.bind()
		}
		stop := func() {
			cancel()
			c.pausePoll()
			c.authWorkers.Wait()
			if desktop != nil {
				desktop.workers.Wait()
			}
		}
		until := func(stage string, ok func() bool) {
			t.Helper()
			for !ok() {
				(awaitDesktopFixture(t, ctx, updates, stage))()
			}
		}
		return c, until, stop
	}
	c, until, stop := newClient(false)
	defer stop()
	before := time.Now()
	c.login(user, password)
	until("interactive login", func() bool { return c.page.Username == user && !c.page.Busy })
	id, token := c.deviceID, c.token
	if c.expiresAt.Before(before.Add(89*24*time.Hour)) || c.expiresAt.After(time.Now().Add(90*24*time.Hour)) {
		t.Fatal("unexpected absolute session lifetime")
	}
	stop()

	guestDir := filepath.Join(config, "guest-fixture")
	key, err := loadGuestDeviceKeyIn(guestDir, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	g, err := api.OpenGuestDesktopReceiver(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	restart()
	if err := api.RenewGuestDesktopReceiver(t.Context(), g.Token); err == nil {
		t.Fatal("a stale guest receiving lease survived the server restart")
	}
	reopenedKey, err := loadGuestDeviceKeyIn(guestDir, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	again, err := api.OpenGuestDesktopReceiver(t.Context(), reopenedKey)
	if err != nil || again.DeviceID == "" || again.DeviceID != g.DeviceID || again.Token == g.Token {
		t.Fatalf("guest number or fresh lease did not survive reopen: %v", err)
	}
	if err := api.CloseGuestDesktopReceiver(t.Context(), again.Token); err != nil {
		t.Fatal(err)
	}

	resumed, until, stopResumed := newClient(true)
	defer stopResumed()
	beforeRestore := writes.Load()
	if resumed.page.Username != "" {
		t.Fatal("displayed authenticated state before verification")
	}
	resumed.restoreAccount()
	until("remembered login after restart", func() bool {
		return resumed.page.Username == user && !resumed.page.Desktop.Applying
	})
	if resumed.deviceID != id || resumed.token != token || !resumed.expiresAt.Equal(c.expiresAt) ||
		resumed.page.Desktop.Mode != desktopui.AccountReceiveTrusted || resumed.page.Desktop.Guest.Enabled || writes.Load() <= beforeRestore {
		t.Fatal("verified restore did not bind the default account receiver to the saved identity")
	}
	if len(resumed.page.Devices) != 1 || !resumed.page.Devices[0].Current {
		t.Fatal("restored directory should contain only the current device")
	}
	resumed.page.Desktop.OnMode(desktopui.AccountReceiveAsk)
	until("manual confirmation lease", func() bool { return !resumed.page.Desktop.Applying })
	stopResumed()

	// The old default Ask was never saved. An explicit Ask must survive a
	// fresh controller, and closing must survive both a restart and login.
	asking, until, stopAsking := newClient(true)
	defer stopAsking()
	asking.restoreAccount()
	until("restore explicit ask", func() bool {
		return asking.page.Username == user && !asking.page.Desktop.Applying
	})
	if asking.page.Desktop.Mode != desktopui.AccountReceiveAsk || asking.page.Desktop.Guest.Enabled {
		t.Fatal("explicit ask was promoted to unattended access")
	}
	asking.page.Desktop.OnMode(desktopui.AccountReceiveOff)
	until("stop receiving", func() bool { return asking.desktop.receiver == nil })
	stopAsking()
	restart()

	disabled, until, stopDisabled := newClient(true)
	defer stopDisabled()
	beforeRestore = writes.Load()
	disabled.restoreAccount()
	until("restore explicit off", func() bool { return disabled.page.Username == user })
	v := &disabled.page.Desktop
	if v.Mode != desktopui.AccountReceiveOff || v.ResumeMode != desktopui.AccountReceiveAsk || v.Guest.Enabled ||
		disabled.desktop.receiver != nil || writes.Load() != beforeRestore {
		t.Fatal("explicit shutdown was lost or enabled a receiver during restore")
	}
	disabled.logout()
	until("confirmed logout", func() bool { return !disabled.page.Busy })
	if _, err := disabled.vault.Load(); !errors.Is(err, os.ErrNotExist) || disabled.page.Username != "" {
		t.Fatalf("logout left locally recoverable login state: %v", err)
	}
	stopDisabled()
	restart()
	if _, err := api.Devices(t.Context(), token); !errors.Is(err, account.ErrSession) {
		t.Fatalf("revoked login restored after a second accountd restart: %v", err)
	}
	// A new token for the same enrollment must keep the explicit shutdown.
	next, until, stopNext := newClient(true)
	defer stopNext()
	next.login(user, password)
	until("login with fresh credentials", func() bool { return !next.page.Busy })
	v = &next.page.Desktop
	if next.deviceID != id || next.token == "" || next.token == token || next.desktop.receiver != nil ||
		v.Mode != desktopui.AccountReceiveOff || v.ReceiveOnLogin || v.ResumeMode != desktopui.AccountReceiveAsk {
		t.Fatal("new interactive login lost the saved account receiving policy")
	}
}

func TestMainWindowLockAcrossProcesses(t *testing.T) {
	if args := flag.Args(); len(args) == 3 && args[0] == "fixture-main-lock" {
		release, err := acquireMainInstanceIn(args[1])
		if args[2] == "busy" {
			if !mainInstanceBusy(err) {
				if release != nil {
					release()
				}
				t.Fatalf("second process acquired the main-window lock: %v", err)
			}
		} else if err != nil {
			t.Fatalf("main-window lock stayed busy after the owner left: %v", err)
		} else {
			release()
		}
		return
	}
	dir := t.TempDir()
	release, err := acquireMainInstanceIn(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	probe := func(expected string) {
		t.Helper()
		ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
		defer stop()
		cmd := exec.CommandContext(ctx, exe, "-test.run=^TestMainWindowLockAcrossProcesses$", "--", "fixture-main-lock", dir, expected)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("Windows lock probe (%s): %v\n%s", expected, err, out)
		}
	}
	probe("busy")
	release()
	probe("available")
}
