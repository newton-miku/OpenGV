package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"opengv/internal/account"
	"opengv/internal/accountsession"
	"opengv/internal/desktopui"
)

type emptyGuestRestoreVault struct{ accountVault }

func (emptyGuestRestoreVault) Load() (accountsession.Record, error) {
	return accountsession.Record{}, os.ErrNotExist
}

func TestGuestDisplayRecovery(t *testing.T) {
	for _, stage := range []string{"guest-canceled", "guest-key-failed", "login-installation-failed", "login-rejected"} {
		t.Run(stage, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("APPDATA", dir)
			t.Setenv("LOCALAPPDATA", dir)
			t.Setenv("XDG_CONFIG_HOME", dir)
			var requests, logins atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.URL.Path == "/v1/login" && r.Method == http.MethodPost {
					logins.Add(1)
				}
				w.WriteHeader(http.StatusUnauthorized)
			}))
			defer srv.Close()
			api, err := account.NewClient(srv.URL, true)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			q := make(chan func(), 16)
			post := func(f func()) { q <- f }
			app := &desktopui.App{}
			const id = "381759246"
			i := &guestDisplayIdentity{ctx: ctx, page: &app.Account, post: post, key: reuseGuestDeviceKey(account.NewViewKey),
				reserve: func(context.Context, *account.ViewKey) (string, error) { return id, nil },
			}
			d := &accountDesktopController{ctx: ctx, app: app, api: api, update: post, ice: desktopICE{LoopbackOnly: true}, guestDisplay: i,
				guestKey: func() (*account.ViewKey, error) { return nil, os.ErrPermission },
			}
			c := &accountController{ctx: ctx, page: &app.Account, api: api, update: post, vault: emptyGuestRestoreVault{}, guestDisplay: i,
				deviceName: "fixture", installation: func() (string, error) { return account.NewSecret(), nil },
			}
			defer func() { cancel(); c.authWorkers.Wait(); d.workers.Wait(); i.workers.Wait() }()
			c.bind()
			d.bind()
			switch stage {
			case "guest-canceled", "guest-key-failed":
				started := make(chan struct{})
				var attempts atomic.Int32
				i.reserve = func(ctx context.Context, _ *account.ViewKey) (string, error) {
					if attempts.Add(1) == 1 {
						close(started)
						<-ctx.Done()
						return "", ctx.Err()
					}
					return id, nil
				}
				i.lookup()
				awaitDesktopFixture(t, ctx, started, "first passive lookup")
				d.setGuestReceiving(true)
				if stage == "guest-canceled" {
					d.setGuestReceiving(false)
				}
				for d.receiver != nil {
					awaitDesktopFixture(t, ctx, q, "return to off")()
				}
			case "login-installation-failed", "login-rejected":
				c.restoreAccount() // queue an empty-vault result; login supersedes it before the UI consumes it
				if stage == "login-installation-failed" {
					c.installation = func() (string, error) { return "", os.ErrPermission }
				}
				c.login("fixture", "fixture9pass")
				for c.page.Busy {
					awaitDesktopFixture(t, ctx, q, "login rejected")()
				}
			}
			c.authWorkers.Wait()
			d.workers.Wait()
			i.workers.Wait()
			for len(q) != 0 {
				(<-q)()
			}
			var wantRequests int32
			if stage == "login-rejected" {
				wantRequests = 1
			}
			if app.DisplayDeviceID() != id || i.cancel != nil || c.page.Desktop.Guest.Enabled || app.CurrentDeviceID() != "" || c.token != "" {
				t.Fatal("interrupted startup failed to recover a display-only guest identity")
			}
			if shareID, code := app.ShareDeviceCredentials(); shareID != "" || code != "" || requests.Load() != wantRequests || logins.Load() != wantRequests {
				t.Fatal("recovery exposed credentials or contacted a receiver route")
			}
		})
	}
}
