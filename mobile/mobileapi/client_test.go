package mobileapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"opengv/internal/account"
)

const fixturePass = "local-fixture-pass-A9"

// No outbound service or credentials. Only the test harness opts into literal loopback HTTP.
func localAccount(t *testing.T, wrap func(http.Handler) http.Handler) (*account.Client, string) {
	t.Helper()
	db, err := account.OpenServer(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err = db.AddUser("alice", fixturePass); err != nil {
		t.Fatal(err)
	}
	h := http.Handler(db)
	if wrap != nil {
		h = wrap(h)
	}
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	a, err := account.NewClient(s.URL, true)
	if err != nil {
		t.Fatal(err)
	}
	return a, s.URL
}

func TestPublicOriginRequiresHTTPS(t *testing.T) {
	for _, origin := range []string{"", "http://127.0.0.1:39001", "https://user:secret@example.test", "https://example.test/v1", "https://example.test?token=x", "https://example.test/#access"} {
		if c, e := NewClient(origin); e == nil {
			c.Close()
			t.Fatalf("accepted a non-origin or plaintext endpoint: %q", origin)
		}
	}
	c, err := NewClient("https://example.test")
	if err != nil {
		t.Fatal(err)
	}
	c.Close() // construction does not contact the origin
}

func TestAccountDirectorySharedProfileLifetime(t *testing.T) {
	api, _ := localAccount(t, nil)
	phone := makeClient(api, productDial)
	defer phone.Close()
	if _, err := phone.Login("alice", fixturePass, account.NewSecret(), "Phone"); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	pc, err := api.Login(ctx, account.LoginRequest{
		Username: "alice", Password: fixturePass, Installation: account.NewSecret(), DeviceName: "Desktop",
	})
	if err != nil {
		t.Fatal(err)
	}
	p := account.DeviceProfile{
		CPU: "Example CPU", GPU: "Example GPU", OS: "Windows", MemoryMiB: 16384,
		UUID: "12345678-1234-4567-8123-123456789abc", NICMAC: "02:11:22:33:44:55",
	}
	if err := api.ReportDeviceProfile(ctx, pc.Token, p); err != nil {
		t.Fatal(err)
	}
	check := func(want bool) {
		t.Helper()
		raw, err := phone.Devices()
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{p.UUID, p.NICMAC, pc.Token, "lastActiveIP", "nicMAC", "uuid"} {
			if strings.Contains(raw, secret) {
				t.Fatal("private field in mobile directory")
			}
		}
		var s account.Snapshot
		if json.Unmarshal([]byte(raw), &s) != nil || len(s.Devices) != 2 {
			t.Fatal("invalid mobile directory")
		}
		for _, row := range s.Devices {
			shared := want && row.ID == pc.Snapshot.DeviceID
			if (row.Profile != nil) != shared || shared && (row.Profile.CPU != p.CPU ||
				row.Profile.GPU != p.GPU || row.Profile.MemoryMiB != p.MemoryMiB) {
				t.Fatal("wrong mobile device profile visibility")
			}
		}
	}
	check(false)
	on, err := api.SetDeviceProfileSharing(ctx, pc.Token, account.ProfileSharing{Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	check(true)
	if _, err := api.SetDeviceProfileSharing(ctx, pc.Token, account.ProfileSharing{Revision: on.Revision}); err != nil {
		t.Fatal(err)
	}
	check(false)
}

func TestAccountLifecycleAgainstRealBroker(t *testing.T) {
	api, _ := localAccount(t, nil)
	c := makeClient(api, productDial)
	defer c.Close()
	if _, err := c.Devices(); !errors.Is(err, account.ErrSession) {
		t.Fatalf("anonymous devices: %v", err)
	}
	install := account.NewSecret()
	if _, err := c.Login("alice", "incorrect-N4", install, "手机"); !errors.Is(err, account.ErrCredentials) {
		t.Fatalf("bad credentials: %v", err)
	}
	token, err := c.Login(" ALICE ", fixturePass, install, "我的手机")
	if err != nil || !account.ValidSecret(token) {
		t.Fatalf("login returned a bad result (%v)", err)
	}
	if err = c.Restore(account.NewSecret()); !errors.Is(err, errAuthBusy) {
		t.Fatalf("replaced a live identity: %v", err)
	}
	pc, err := api.Login(t.Context(), account.LoginRequest{Username: "alice", Password: fixturePass, Installation: account.NewSecret(), DeviceName: "我的 PC"})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := c.Devices()
	if err != nil {
		t.Fatal(err)
	}
	var s account.Snapshot
	if err = json.Unmarshal([]byte(raw), &s); err != nil {
		t.Fatal(err)
	}
	if s.Username != "alice" || len(s.Devices) != 2 || s.DeviceID == pc.Snapshot.DeviceID || strings.Contains(raw, token) || strings.Contains(raw, install) {
		t.Fatal("real directory lacked isolation or contained a secret")
	}
	if _, err = c.Connect(s.DeviceID, "directory", ""); err == nil {
		t.Fatal("self-connection was allowed")
	}
	for _, tc := range [][3]string{{"bad", "directory", ""}, {pc.Snapshot.DeviceID, "consent", "not-allowed"}, {pc.Snapshot.DeviceID, "password", ""}, {pc.Snapshot.DeviceID, "other", ""}, {pc.Snapshot.DeviceID, "password", strings.Repeat("s", 257)}} {
		if id, err := c.Connect(tc[0], tc[1], tc[2]); id != 0 || err == nil {
			t.Fatalf("invalid dial started (%s)", tc[1])
		}
	}
	c.Close() // foreground Activity destruction is local, not remote logout
	reopened := makeClient(api, productDial)
	defer reopened.Close()
	if err = reopened.Restore(token); err != nil {
		t.Fatalf("keystore restore: %v", err)
	}
	if err = reopened.Logout(); err != nil {
		t.Fatal(err)
	}
	if _, err = api.Devices(t.Context(), token); !errors.Is(err, account.ErrSession) {
		t.Fatalf("bearer still valid at broker: %v", err)
	}
	if _, err = reopened.Devices(); !errors.Is(err, account.ErrSession) {
		t.Fatalf("bearer still valid locally: %v", err)
	}
	if err = reopened.Restore(token); !errors.Is(err, account.ErrSession) {
		t.Fatalf("restored revoked bearer: %v", err)
	}
}

func TestTransientDirectoryErrorKeepsLoginButRevocationDropsIt(t *testing.T) {
	var unavailable atomic.Bool
	api, _ := localAccount(t, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if unavailable.Load() && r.URL.Path == "/v1/devices" {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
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
	unavailable.Store(true)
	if _, err = c.Devices(); !errors.Is(err, account.ErrService) {
		t.Fatalf("wrong transient error: %v", err)
	}
	unavailable.Store(false)
	if _, err = c.Devices(); err != nil {
		t.Fatalf("discarded identity on temporary failure: %v", err)
	}
	if err = api.Logout(t.Context(), token); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Devices(); !errors.Is(err, account.ErrSession) {
		t.Fatalf("missing server revocation: %v", err)
	}
	if id, err := c.Connect("987654321", "consent", ""); id != 0 || !errors.Is(err, account.ErrSession) {
		t.Fatal("revoked local identity could start an attempt")
	}
}

func TestLocalCloseVersusExplicitLogoutDuringRestore(t *testing.T) {
	for _, tc := range []struct {
		name   string
		logout bool
	}{{"local-close", false}, {"explicit-logout", true}} {
		t.Run(tc.name, func(t *testing.T) {
			started := make(chan struct{})
			var first atomic.Bool
			api, _ := localAccount(t, func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/v1/devices" && first.CompareAndSwap(false, true) {
						close(started)
						<-r.Context().Done()
						return
					}
					next.ServeHTTP(w, r)
				})
			})
			u, err := api.Login(t.Context(), account.LoginRequest{Username: "alice", Password: fixturePass, Installation: account.NewSecret(), DeviceName: "手机"})
			if err != nil {
				t.Fatal(err)
			}
			c := makeClient(api, productDial)
			defer c.Close()
			done := make(chan error, 1)
			go func() { done <- c.Restore(u.Token) }()
			select {
			case <-started:
			case <-time.After(3 * time.Second):
				t.Fatal("restore never contacted local broker")
			}
			if tc.logout {
				if err = c.Logout(); err != nil {
					t.Fatal(err)
				}
			} else {
				c.Close()
			}
			select {
			case err = <-done:
				if !errors.Is(err, errChanged) && !errors.Is(err, context.Canceled) {
					t.Fatalf("stale result: %v", err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("restore was not canceled")
			}
			if _, err = c.Devices(); err == nil {
				t.Fatal("stale restore reattached identity")
			}
			_, err = api.Devices(t.Context(), u.Token)
			if (tc.logout && !errors.Is(err, account.ErrSession)) || (!tc.logout && err != nil) {
				t.Fatalf("wrong remote revocation for %s: %v", tc.name, err)
			}
		})
	}
}
