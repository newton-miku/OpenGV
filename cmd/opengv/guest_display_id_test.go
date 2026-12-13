package main

import (
	"context"
	"errors"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"opengv/internal/account"
	"opengv/internal/desktopui"
)

// Drive the same option and reservation policy as the desktop entry point.
func TestGuestIDLookupDefaultsOn(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want int32
	}{
		{"default", nil, 1},
		{"disabled", []string{"-guest-id-lookup=false"}, 0},
		{"enabled", []string{"-guest-id-lookup"}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fs := flag.NewFlagSet(tc.name, flag.ContinueOnError)
			online := registerGuestIDLookup(fs)
			if err := fs.Parse(tc.args); err != nil {
				t.Fatal(err)
			}
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.Method != http.MethodPost || r.URL.Path != "/v1/desktop/guest-identity" {
					t.Errorf("unexpected guest request: %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"deviceId":"483927164"}`))
			}))
			defer srv.Close()
			api, err := account.NewClient(srv.URL, true)
			if err != nil {
				t.Fatal(err)
			}
			app := &desktopui.App{}
			app.Account.Configured = true
			updates := make(chan func(), 8)
			id := newGuestDisplayIdentity(t.Context(), &app.Account, func(f func()) { updates <- f }, account.NewViewKey, srv.URL, guestIDReservation(api, *online))
			id.load, id.save = nil, nil // fresh installation; never touch the real user profile
			id.lookup()
			id.workers.Wait()
			for len(updates) != 0 {
				(<-updates)()
			}
			wantID := ""
			if tc.want != 0 {
				wantID = "483927164"
			}
			share, code := app.ShareDeviceCredentials()
			if requests.Load() != tc.want || app.DisplayDeviceID() != wantID || app.CurrentDeviceID() != "" || app.Account.Desktop.Guest.Enabled || share != "" || code != "" {
				t.Fatalf("unexpected guest lookup result: requests=%d, label=%q, active=%t", requests.Load(), app.DisplayDeviceID(), app.Account.Desktop.Guest.Enabled)
			}
		})
	}
}

// Exercise both the new broker and an old broker (only the identity route is
// missing). No capture, real user profiles, public signaling or remote input.
func TestGuestDisplayBrokerLifecycle(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		name := "current"
		if legacy {
			name = "legacy"
		}
		t.Run(name, func(t *testing.T) {
			config := t.TempDir()
			t.Setenv("APPDATA", config)
			t.Setenv("LOCALAPPDATA", config)
			t.Setenv("XDG_CONFIG_HOME", config)
			db, err := account.OpenServer(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if err := db.EnableGuestDesktop(); err != nil {
				t.Fatal(err)
			}
			var lookups, leases atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost {
					switch r.URL.Path {
					case "/v1/desktop/guest-identity":
						lookups.Add(1)
						if legacy {
							http.NotFound(w, r)
							return
						}
					case "/v1/desktop/guest-receiver":
						leases.Add(1)
					}
				}
				db.ServeHTTP(w, r)
			}))
			defer srv.Close()
			api, err := account.NewClient(srv.URL, true)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			updates := make(chan func(), 32)
			post := func(f func()) {
				select {
				case updates <- f:
				case <-ctx.Done():
				}
			}
			until := func(stage string, ready func() bool) {
				t.Helper()
				for !ready() {
					(awaitDesktopFixture(t, ctx, updates, stage))()
				}
			}
			app := &desktopui.App{}
			c := &accountController{ctx: ctx, api: api, page: &app.Account, update: post}
			c.bind()
			key := reuseGuestDeviceKey(account.NewViewKey)
			c.guestDisplay = newGuestDisplayIdentity(ctx, c.page, c.publish, key, srv.URL, api.ReserveGuestDeviceID)
			d := &accountDesktopController{ctx: ctx, app: app, api: api, update: post, ice: desktopICE{LoopbackOnly: true}, guestKey: key, guestDisplay: c.guestDisplay}
			defer func() { cancel(); c.authWorkers.Wait(); d.workers.Wait(); c.guestDisplay.workers.Wait() }()
			d.bind()
			c.desktop = d
			c.restoreAccount() // empty vault must not open a lease
			until("lookup without receiver", func() bool { return c.guestDisplay.cancel == nil })
			initial := app.DisplayDeviceID()
			if app.Account.Desktop.GuestLookupPending || (app.Account.Desktop.GuestLookupNotice != "") != legacy {
				t.Fatal("lookup state inconsistent")
			}
			if lookups.Load() != 1 || leases.Load() != 0 || d.receiver != nil || app.CurrentDeviceID() != "" ||
				(legacy && initial != "") || (!legacy && !desktopDeviceID(initial)) {
				t.Fatal("startup conflated an address lookup with reception")
			}
			d.setGuestReceiving(true)
			g := &app.Account.Desktop.Guest
			until("explicit guest registration", func() bool { return g.Enabled && !g.Busy && desktopDeviceID(g.DeviceID) })
			id := app.DisplayDeviceID()
			if leases.Load() != 1 || id != g.DeviceID || (!legacy && id != initial) {
				t.Fatal("explicit lease did not use the same public identity")
			}
			if shareID, code := app.ShareDeviceCredentials(); shareID != id || len(code) != 8 {
				t.Fatal("active receiver cannot share its own current temporary code")
			}
			d.setGuestReceiving(false)
			until("guest lease closed", func() bool { return !g.Enabled && !g.Busy && d.receiver == nil })
			if id != app.DisplayDeviceID() || app.CurrentDeviceID() != "" {
				t.Fatal("closing reception did not retain a display-only label")
			}
			if shareID, code := app.ShareDeviceCredentials(); shareID != "" || code != "" {
				t.Fatal("disabled receiver exposed ID and code as current credentials")
			}
			c.guestDisplay.workers.Wait() // complete protected cache write before reopening
			app.Account.Desktop.GuestDisplayID = ""
			c.desktop = nil // no media controller (e.g. invalid ICE): lookup still works
			c.guestDisplay = newGuestDisplayIdentity(ctx, c.page, c.publish, key, srv.URL, api.ReserveGuestDeviceID)
			c.restoreAccount()
			until("reopened identity", func() bool { return c.guestDisplay.cancel == nil })
			if lookups.Load() != 2 || leases.Load() != 1 || app.CurrentDeviceID() != "" ||
				((!legacy || runtime.GOOS == "windows") && app.DisplayDeviceID() != id) {
				t.Fatal("reopened idle identity was absent, wrong or reachable")
			}
			c.desktop = d
			// Both logout and remote revocation must return to the passive path.
			for _, logout := range []bool{true, false} {
				before := lookups.Load()
				c.token = account.NewSecret() // an already-revoked fixture token
				c.page.SetDirectory("fixture", nil)
				if logout {
					c.logout()
				} else {
					c.acceptSnapshot(account.Snapshot{}, account.ErrSession)
				}
				until("signed out and idle", func() bool { return !c.page.Busy && lookups.Load() > before && c.guestDisplay.cancel == nil })
				if leases.Load() != 1 || c.token != "" || g.Enabled || d.receiver != nil {
					t.Fatal("logout/revocation reopened a guest receiver")
				}
			}
		})
	}
}

func TestCanceledGuestDisplayLookupRejectsQueuedResults(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	page := &desktopui.AccountPage{Configured: true}
	q := make(chan func(), 4)
	var saves atomic.Int32
	i := &guestDisplayIdentity{ctx: ctx, page: page, post: func(f func()) { q <- f }, key: account.NewViewKey,
		load:    func(string) (string, error) { return "483927164", nil },
		reserve: func(context.Context, *account.ViewKey) (string, error) { return "715428963", nil },
		save:    func(string, string) error { saves.Add(1); return nil },
	}
	i.lookup()
	i.workers.Wait() // both UI callbacks are queued but have not run
	i.stop()
	page.SetDirectory("alice", nil)
	page.SetDirectory("", nil) // same signed-out state, different operation
	for len(q) > 0 {
		(<-q)()
	}
	i.workers.Wait()
	if page.Desktop.GuestDisplayID != "" || saves.Load() != 0 {
		t.Fatal("late lookup changed or persisted the identity after a session transition")
	}
}

func TestReuseGuestDeviceKeyRetriesStorageFailure(t *testing.T) {
	var calls int
	key := reuseGuestDeviceKey(func() (*account.ViewKey, error) {
		calls++
		if calls == 1 {
			return nil, os.ErrPermission
		}
		return account.NewViewKey()
	})
	if _, err := key(); !errors.Is(err, os.ErrPermission) {
		t.Fatal("first key load did not report its storage failure")
	}
	a, err := key()
	if err != nil || a == nil {
		t.Fatal("key load never retried after storage recovered")
	}
	b, err := key()
	if err != nil || a != b || calls != 2 {
		t.Fatal("passive lookup and receiver did not reuse the recovered key")
	}
}
