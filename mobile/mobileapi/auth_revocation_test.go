package mobileapi

import (
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"opengv/internal/account"
)

// A restricted or not-yet-validated saved bearer is not a local identity.
// Explicit sign-out should still revoke it at the original real localhost broker.
func TestLogoutAfterRestrictedDirectoryOrIncompleteRestore(t *testing.T) {
	for _, mode := range []string{"policy-directory", "policy-restore", "temporary-restore"} {
		t.Run(mode, func(t *testing.T) {
			var unavailable atomic.Bool
			api, _ := localAccount(t, func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if unavailable.Load() && r.URL.Path == "/v1/devices" {
						if mode == "temporary-restore" {
							w.WriteHeader(http.StatusServiceUnavailable)
						} else {
							w.Header().Set("X-OpenGV-Policy", "blocked")
							w.WriteHeader(http.StatusForbidden)
						}
						return
					}
					next.ServeHTTP(w, r)
				})
			})
			c := makeClient(api, productDial)
			defer c.Close()
			u, err := api.Login(t.Context(), account.LoginRequest{Username: "alice", Password: fixturePass, Installation: account.NewSecret(), DeviceName: "手机"})
			if err != nil {
				t.Fatal(err)
			}
			if mode == "policy-directory" {
				if err = c.Restore(u.Token); err != nil {
					t.Fatal(err)
				}
			}
			unavailable.Store(true)
			if mode == "policy-directory" {
				_, err = c.Devices()
			} else {
				err = c.Restore(u.Token)
			}
			wantErr := account.ErrPolicyBlocked
			if mode == "temporary-restore" {
				wantErr = account.ErrService
			}
			if !errors.Is(err, wantErr) {
				t.Fatalf("wrong failure class: %v", err)
			}
			if id, err := c.Connect("987654321", "consent", ""); id != 0 || !errors.Is(err, account.ErrSession) {
				t.Fatal("unvalidated identity could begin an attempt")
			}
			if err = c.Logout(); err != nil {
				t.Fatal(err)
			}
			unavailable.Store(false)
			if _, err = api.Devices(t.Context(), u.Token); !errors.Is(err, account.ErrSession) {
				t.Fatalf("logout left the durable session at the broker: %v", err)
			}
		})
	}
}

func TestClientAuthWaitsForRemoteLogout(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	api, _ := localAccount(t, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/logout" {
				close(entered)
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	})
	c := makeClient(api, productDial)
	defer c.Close()
	token, err := c.Login("alice", fixturePass, account.NewSecret(), "手机")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- c.Logout() }()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("no logout request reached the test broker")
	}
	restoreErr := c.Restore(token)
	close(release)
	if err = <-done; err != nil || !errors.Is(restoreErr, errAuthBusy) {
		t.Fatalf("incorrect logout serialization: logout=%v restore=%v", err, restoreErr)
	}
	if id, err := c.Connect("987654321", "consent", ""); id != 0 || !errors.Is(err, account.ErrSession) {
		t.Fatal("logout returned with an attached local identity")
	}
}
