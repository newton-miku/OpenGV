package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"opengv/internal/account"
	"opengv/internal/accountsession"
	"opengv/internal/desktopui"
)

// The client under test has its own HTTP client, protected slot and UI queue.
// Start neither media nor the real device profile/wallpaper collectors.
func revocationClient(t *testing.T, origin string) (*accountController, fixtureUIQueue) {
	t.Helper()
	api, err := account.NewClient(origin, true)
	if err != nil {
		t.Fatal(err)
	}
	q := make(fixtureUIQueue, 32)
	ctx, cancel := context.WithCancel(t.Context())
	app := &desktopui.App{}
	c := &accountController{ctx: ctx, page: &app.Account, api: api, update: q.post, vault: openAccountVault(origin)}
	c.profile = &deviceProfileShare{page: c.page, api: api, post: q.post}
	c.wallpapers.configure(api, true)
	d := &accountDesktopController{ctx: ctx, api: api, app: app, update: q.post, profile: c.profile, ice: desktopICE{LoopbackOnly: true}}
	c.desktop = d
	c.bind()
	d.bind()
	t.Cleanup(func() {
		cancel()
		c.authWorkers.Wait()
		d.workers.Wait()
		c.profile.workers.Wait()
	})
	if c.vault == nil {
		t.Fatal("no isolated Windows vault")
	}
	return c, q
}

func checkRevokedClient(t *testing.T, c *accountController) {
	t.Helper()
	d, page := c.desktop, c.page
	if c.token != "" || c.deviceID != "" || !c.expiresAt.IsZero() || c.cancelRestore != nil || c.pollCancel != nil ||
		page.Busy || page.Username != "" || len(page.Devices) != 0 || page.Message != account.ErrSession.Error() {
		t.Fatal("revoked client still has a login or directory")
	}
	if d.login != (desktopLogin{}) || d.receiver != nil || d.window != nil || d.passwords != nil ||
		page.Desktop.Mode != desktopui.AccountReceiveOff || page.Desktop.Guest.Enabled || page.Desktop.IDTemporary != "" ||
		page.Desktop.ReceiveOnLogin || page.Desktop.OnCancel != nil || d.app.CurrentDeviceID() != "" {
		t.Fatal("revoked client retained desktop authority or fell back to guest reception")
	}
	if c.profile.target != nil || page.Profile.OnShare != nil || page.Profile.Active != nil ||
		c.wallpapers.session != nil || page.Wallpaper != nil || page.WallpaperJPEG != nil {
		t.Fatal("revoked account retained profile or wallpaper access")
	}
	if id, code := d.app.ShareDeviceCredentials(); id != "" || code != "" {
		t.Fatal("revoked device still shared credentials")
	}
	if got, err := c.vault.Load(); !errors.Is(err, os.ErrNotExist) || errors.Is(err, accountsession.ErrExpired) || got != (accountsession.Record{}) {
		t.Fatal("revoked credential was not removed", err)
	}
}

func TestAccountRemovalSignsOutReceivingClient(t *testing.T) {
	isolateGuestDisplayConfig(t)
	t.Setenv("OGV_DESKTOP_TEST_SERVER", "")
	origin, ownerAPI, owner, remote, _ := setupDesktopAppFixture(t)
	c, q := revocationClient(t, origin)
	if err := c.remember(remote); err != nil {
		t.Fatal(err)
	}
	c.restoreAccount()
	d := c.desktop
	q.until(t, func() bool { return c.token != "" && !c.page.Desktop.Applying })
	id, code := d.app.ShareDeviceCredentials()
	if id != remote.Snapshot.DeviceID || code == "" || d.receiver == nil || c.profile.target == nil ||
		c.wallpapers.session == nil || c.page.Desktop.Mode != desktopui.AccountReceiveTrusted {
		t.Fatal("fixture did not restore a verified, receiving client")
	}
	oldPreview := c.wallpapers.session
	window, closeWindow := context.WithCancel(c.ctx)
	defer closeWindow()
	d.window = &desktopWindowRun{cancel: closeWindow}
	c.page.Desktop.OnCancel = closeWindow

	// Only the owner acts. No refresh, injected logout, or test poll on
	// the victim: its real receiver must wake the 20 s directory heartbeat.
	if err := ownerAPI.RemoveDevice(t.Context(), owner.Token, id); err != nil {
		t.Fatal(err)
	}
	q.until(t, func() bool { return c.token == "" && d.receiver == nil })
	checkRevokedClient(t, c)
	if window.Err() == nil || oldPreview.ctx.Err() == nil {
		t.Fatal("outgoing window or preview not canceled")
	}
	if got, err := ownerAPI.Devices(t.Context(), owner.Token); err != nil || got.DeviceID != owner.Snapshot.DeviceID || len(got.Devices) != 1 {
		t.Fatal("the deleting device lost its own login", err)
	}
}

func TestAccountAuxiliaryRejectionRechecksBeforeClearing(t *testing.T) {
	isolateGuestDisplayConfig(t)
	t.Setenv("OGV_DESKTOP_TEST_SERVER", "")
	origin, ownerAPI, owner, remote, _ := setupDesktopAppFixture(t)
	c, q := revocationClient(t, origin)
	c.desktop = nil // valid login, no ID receiving lease (e.g. no ICE)
	if err := c.remember(remote); err != nil {
		t.Fatal(err)
	}
	c.restoreAccount()
	q.until(t, func() bool { return c.token != "" })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	api := c.api.(*account.Client)
	if _, err := api.PendingWebIDs(ctx, remote.Token); !errors.Is(err, account.ErrSession) {
		t.Fatal("expected a host-only rejection without a lease", err)
	}
	awaitDesktopFixture(t, ctx, q, "directory recheck after host 401")()
	if saved, err := c.vault.Load(); err != nil || saved.Token != remote.Token || c.token != remote.Token || c.page.Message != "" {
		t.Fatal("a lease rejection destroyed a valid login", err)
	}

	// A real directory rejection can arrive after the protected slot has
	// changed but before the new login has been published on the UI thread.
	if err := ownerAPI.RemoveDevice(ctx, owner.Token, remote.Snapshot.DeviceID); err != nil {
		t.Fatal(err)
	}
	c.refresh()
	rejected := awaitDesktopFixture(t, ctx, q, "revoked directory response")
	if err := c.remember(owner); err != nil {
		t.Fatal(err)
	}
	rejected()
	if saved, err := c.vault.Load(); err != nil || saved.Token != owner.Token || c.token != "" || c.page.Username != "" {
		t.Fatal("revocation did not clear just the old UI login", err)
	}
}

// A stale directory can still offer removal after the target logged out.
// Its enrollment survives with Login == nil on both sides of the deletion.
func TestAccountRevocationQRWaitingPageAfterLogout(t *testing.T) {
	isolateGuestDisplayConfig(t)
	db, err := account.OpenServer(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.EnableQRLogin(); err != nil {
		t.Fatal(err)
	}
	const user = "revocation-qr"
	password := account.NewSecret()
	if err := db.AddUser(user, password); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(db)
	t.Cleanup(srv.Close)
	c, q := revocationClient(t, srv.URL)
	api := c.api.(*account.Client)
	ctx := t.Context()
	login := func(install, name string) account.LoginResult {
		t.Helper()
		result, err := api.Login(ctx, account.LoginRequest{Username: user, Password: password, Installation: install, DeviceName: name})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	install := account.NewSecret()
	desk := login(install, "Desktop")
	phone := login(account.NewSecret(), "Phone")
	if err := api.Logout(ctx, desk.Token); err != nil {
		t.Fatal(err)
	}

	camera := &qrCamera{api, make(chan account.QRLoginTicket, 2)}
	c.installation = func() (string, error) { return install, nil }
	c.deviceName = "Desktop"
	c.page.OnQRLogin = func() { c.startQRLogin(camera) }
	app := c.desktop.app
	app.Nav = desktopui.NavAccount
	w := newControllerWindow(t, app.View, 920, 680)
	start := func(button string) account.QRLoginTicket {
		t.Helper()
		if err := w.Click(button); err != nil {
			t.Fatal(err)
		}
		q.until(t, func() bool { w.publish(); return w.HasText("登录二维码") })
		return camera.read(t, w)
	}
	ticket := start("扫码登录")
	preview, err := api.InspectQRLogin(ctx, phone.Token, ticket.Payload)
	if err != nil {
		t.Fatal(err)
	}
	c.restoreAccount() // a delayed startup callback must not preempt the QR attempt
	if c.cancelRestore != nil {
		t.Fatal("started background restore over an explicit QR login")
	}
	if err := api.RemoveDevice(ctx, phone.Token, desk.Snapshot.DeviceID); err != nil {
		t.Fatal(err)
	}
	q.until(t, func() bool { w.publish(); return w.HasText(account.ErrQRLoginGone.Error()) })
	if w.HasText("登录二维码") || w.HasText("6 位确认码") || c.token != "" || c.desktop.receiver != nil {
		t.Fatal("revoked review retained a QR image, confirmation or local authority")
	}
	fresh := start("刷新二维码")
	if fresh.Payload == ticket.Payload || w.HasText(account.ErrQRLoginGone.Error()) {
		t.Fatal("refresh retained the revoked QR attempt")
	}
	if code, err := api.ApproveQRLogin(ctx, phone.Token, preview); !errors.Is(err, account.ErrQRLoginGone) || code != "" {
		t.Fatal("refresh revived the removed device's old review", err)
	}
	if state, err := api.PollQRLogin(ctx, fresh); err != nil || state != account.QRLoginPending {
		t.Fatal("new ticket did not require a fresh review", err)
	}
	if _, err := c.vault.Load(); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("waiting for a fresh review changed the remembered login", err)
	}
}

func TestAccountOfflineRemovalAndRememberedRestore(t *testing.T) {
	isolateGuestDisplayConfig(t)
	dir := t.TempDir()
	open := func() *account.Server {
		t.Helper()
		s, err := account.OpenServer(dir)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	db := open()
	t.Cleanup(func() { _ = db.Close() })
	var mu sync.RWMutex
	var outage atomic.Bool
	var writes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writes.Add(1)
		}
		if outage.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		mu.RLock()
		defer mu.RUnlock()
		db.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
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
	const user = "offline-fixture"
	password := account.NewSecret()
	if err := db.AddUser(user, password); err != nil {
		t.Fatal(err)
	}
	login := func(name string) account.LoginResult {
		t.Helper()
		v, err := api.Login(t.Context(), account.LoginRequest{Username: user, Password: password, Installation: account.NewSecret(), DeviceName: name})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	owner, remote := login("Owner"), login("Offline")
	first, q := revocationClient(t, srv.URL)
	if err := first.remember(remote); err != nil {
		t.Fatal(err)
	}
	restart()
	if err := api.RemoveDevice(t.Context(), owner.Token, remote.Snapshot.DeviceID); err != nil {
		t.Fatal(err)
	}
	restart()
	before := writes.Load()
	outage.Store(true)
	first.restoreAccount()
	q.until(t, func() bool { return first.page.Message != "" })
	if first.cancelRestore == nil || first.token != "" || first.desktop.receiver != nil || first.profile.target != nil {
		t.Fatal("503 became a permanent logout or authorized offline desktop access")
	}
	first.stopRestore()
	first.authWorkers.Wait()
	if got, err := first.vault.Load(); err != nil || got.Token != remote.Token {
		t.Fatal("transient restore error erased a remembered login", err)
	}
	outage.Store(false)
	second, q := revocationClient(t, srv.URL)
	second.restoreAccount()
	q.until(t, func() bool { return second.cancelRestore == nil })
	checkRevokedClient(t, second)
	if writes.Load() != before {
		t.Fatal("an unverified restore attempted to open a lease or publish data")
	}
}
