package main

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"net/http/httptest"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"opengv/internal/account"
	"opengv/internal/desktopui"
)

func isolateGuestDisplayConfig(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"APPDATA", "LOCALAPPDATA", "XDG_CONFIG_HOME", "HOME", "USERPROFILE"} {
		t.Setenv(name, dir)
	}
}

// Switching the fixture to this handler simulates an unreachable broker and
// makes even an unsuccessful registration, lookup or profile report fail the test.
func offlineDisplayHandler(t *testing.T) http.Handler {
	t.Helper()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("passive guest sent %s %s to the offline broker", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusServiceUnavailable)
	})
}

// No desktop capture or input: only the home UI, an explicitly opened lease
// on a disposable local broker, and a rejected request to the disabled ID.
func TestHomeKeepsAssignedIDAcrossGuestToggle(t *testing.T) {
	isolateGuestDisplayConfig(t)
	db, err := account.OpenServer(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.EnableGuestDesktop(); err != nil {
		t.Fatal(err)
	}
	var offline atomic.Bool
	deny := offlineDisplayHandler(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if offline.Load() {
			deny.ServeHTTP(w, r)
			return
		}
		db.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	api, err := account.NewClient(srv.URL, true)
	if err != nil {
		t.Fatal(err)
	}
	const user = "displayfixture"
	pw := account.NewSecret()
	if err := db.AddUser(user, pw); err != nil {
		t.Fatal(err)
	}
	sender, err := api.Login(t.Context(), account.LoginRequest{Username: user, Password: pw, Installation: account.NewSecret(), DeviceName: "Display fixture"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	var seed [32]byte // synthetic installation secret, held across the simulated restart
	if _, err := rand.Read(seed[:]); err != nil {
		t.Fatal(err)
	}
	defer clear(seed[:])
	loadKey := func() (*account.ViewKey, error) { return account.NewGuestViewKey(seed) }
	app := &desktopui.App{}
	app.Account.Configured = true
	updates := make(chan func(), 32)
	d := &accountDesktopController{ctx: ctx, app: app, api: api, ice: desktopICE{LoopbackOnly: true},
		guestKey: reuseGuestDeviceKey(loadKey),
		update: func(f func()) {
			select {
			case updates <- f:
			case <-ctx.Done():
			}
		},
	}
	d.guestDisplay = newGuestDisplayIdentity(ctx, &app.Account, d.post, d.guestKey, srv.URL, nil)
	defer func() { stop(); d.workers.Wait(); d.guestDisplay.workers.Wait() }()
	d.bind()
	w := ui.NewTester(app.View, 920, 780)
	click := func(label string) {
		t.Helper()
		if err := w.Click(label); err != nil {
			t.Fatal(err)
		}
		w.Frame()
	}
	until := func(stage string, ready func() bool) {
		t.Helper()
		for !ready() {
			(awaitDesktopFixture(t, ctx, updates, stage))()
			w.Frame()
		}
	}
	click("开始协助")
	click("允许他人远程协助")
	g := &app.Account.Desktop.Guest
	until("initial guest ID", func() bool { return g.Enabled && !g.Busy && desktopDeviceID(g.DeviceID) })
	id, code := g.DeviceID, g.Temporary
	label := id[:3] + " " + id[3:6] + " " + id[6:]
	if !w.HasText(label) || code == "" {
		t.Fatal("active lease did not display its issued ID")
	}
	click("显示验证码")
	if !w.HasText(code) {
		t.Fatal("active credential was not shown after an explicit click")
	}
	click("允许他人远程协助")
	checkOff := func(stage string) {
		t.Helper()
		if !w.HasText(label) {
			t.Errorf("%s: turning off assistance removed the assigned ID from the home card", stage)
		}
		if shareID, pw := app.ShareDeviceCredentials(); shareID != "" || pw != "" || app.CurrentDeviceID() != "" || w.HasText(code) {
			t.Fatal("disabled guest exposed an active ID or credential")
		}
	}
	checkOff("closing")
	until("guest lease closed", func() bool { return !g.Enabled && !g.Busy && d.receiver == nil })
	checkOff("closed")
	viewer, err := account.NewViewKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := api.CreateDesktopIDInvitation(ctx, sender.Token, sender.Snapshot.DeviceID, id, viewer, ""); !errors.Is(err, account.ErrDesktopUnavailable) {
		t.Fatalf("broker did not reject the retained display-only address: %v", err)
	}
	click("允许他人远程协助")
	until("same guest reenabled", func() bool { return g.Enabled && !g.Busy && desktopDeviceID(g.DeviceID) })
	if g.DeviceID != id || !w.HasText(label) || w.HasText(g.Temporary) {
		t.Fatal("reopening changed the assigned ID or carried over the secret reveal state")
	}
	click("允许他人远程协助")
	until("second lease closed", func() bool { return !g.Enabled && !g.Busy && d.receiver == nil })
	stop()
	d.workers.Wait()
	d.guestDisplay.workers.Wait() // cold controllers may read only after the protected write
	offline.Store(true)
	other := httptest.NewServer(deny)
	t.Cleanup(other.Close)
	restored := "" // platforms without protected storage must fail closed
	if runtime.GOOS == "windows" {
		restored = id
	}
	for _, tc := range []struct {
		name, origin, want string
		key                func() (*account.ViewKey, error)
		supersede          bool
	}{
		{"same origin and key", srv.URL, restored, loadKey, false},
		{"rotated key", srv.URL, "", account.NewViewKey, false},
		{"different origin", other.URL, "", loadKey, false},
		{"superseded cached result", srv.URL, restored, loadKey, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkColdGuestDisplay(t, tc.origin, tc.key, tc.want, tc.supersede)
		})
	}
}

// An empty account vault used to enable incoming guest assistance just to get a number.
func TestEmptyVaultDoesNotEnableGuestAssistance(t *testing.T) {
	isolateGuestDisplayConfig(t)
	srv := httptest.NewServer(offlineDisplayHandler(t))
	t.Cleanup(srv.Close)
	checkColdGuestDisplay(t, srv.URL, account.NewViewKey, "", false)
}

// No page, key object, receiver, token or in-memory label from the old process is reused.
func checkColdGuestDisplay(t *testing.T, origin string, loadKey func() (*account.ViewKey, error), want string, supersede bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	api, err := account.NewClient(origin, true)
	if err != nil {
		t.Fatal(err)
	}
	q := make(fixtureUIQueue, 32)
	app := &desktopui.App{}
	p := &app.Account
	var samples atomic.Int32
	s := &deviceProfileShare{page: p, post: q.post, api: api, autoShare: true,
		collect: func(context.Context) account.DeviceProfile { samples.Add(1); return sampleDeviceProfile() },
	}
	key := reuseGuestDeviceKey(loadKey)
	c := &accountController{ctx: ctx, api: api, page: p, update: q.post, profile: s}
	c.guestDisplay = newGuestDisplayIdentity(ctx, p, c.publish, key, origin, nil)
	d := &accountDesktopController{ctx: ctx, app: app, api: api, update: q.post, ice: desktopICE{LoopbackOnly: true},
		guestKey: key, guestDisplay: c.guestDisplay, profile: s}
	c.desktop = d
	defer func() {
		cancel()
		c.authWorkers.Wait()
		d.workers.Wait()
		c.guestDisplay.workers.Wait()
		s.workers.Wait()
	}()
	c.bind()
	d.bind()
	c.restoreAccount()
	if supersede {
		// Both operations end in the same signed-out state. The first result
		// must neither publish its old ID nor cancel the newer pending lookup.
		stale := awaitDesktopFixture(t, ctx, q, "queued cached ID")
		c.guestDisplay.stop()
		c.restoreAccount()
		stale()
		if p.Desktop.GuestDisplayID != "" || c.guestDisplay.cancel == nil {
			t.Fatal("a superseded lookup changed the new operation")
		}
	}
	q.until(t, func() bool { return c.guestDisplay.cancel == nil })
	g := &p.Desktop.Guest
	if got := app.DisplayDeviceID(); got != want {
		t.Fatalf("restarted public label = %q, want %q", got, want)
	}
	if d.receiver != nil || g.Enabled || g.Busy || g.DeviceID != "" || g.Temporary != "" || app.CurrentDeviceID() != "" {
		t.Fatal("a cached label started reception or became a routable ID")
	}
	if id, code := app.ShareDeviceCredentials(); id != "" || code != "" || s.target != nil || p.Profile.OnShare != nil || samples.Load() != 0 {
		t.Fatal("a passive lookup made credentials or device information shareable")
	}
	if want != "" {
		w := ui.NewTester(app.View, 920, 780)
		if err := w.Click("开始协助"); err != nil {
			t.Fatal(err)
		}
		w.Frame()
		if !w.HasText(want[:3] + " " + want[3:6] + " " + want[6:]) {
			t.Fatal("the offline home card did not show the restored label")
		}
	}
}
