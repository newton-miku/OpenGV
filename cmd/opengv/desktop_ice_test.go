package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"opengv/internal/account"
	"opengv/internal/nat"
)

// TestDesktopICEResolution covers dynamic ICE resolution against an isolated
// broker: static fallback before publication, published overrides with
// short-term TURN credentials, admin disable, relay-only failure, and the
// development loopback short-circuit.
func TestDesktopICEResolution(t *testing.T) {
	db, err := account.OpenServer(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	user, password := "icefixture", account.NewSecret()
	if err := db.AddUser(user, password); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(db)
	t.Cleanup(srv.Close)
	api, err := account.NewClient(srv.URL, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.ConfigureAdmin("iceadmin", "ice-admin-password", []byte(strings.Repeat("k", 32))); err != nil {
		t.Fatal(err)
	}
	login, err := api.Login(t.Context(), account.LoginRequest{
		Username: user, Password: password, Installation: account.NewSecret(), DeviceName: "ICE fixture",
	})
	if err != nil {
		t.Fatal(err)
	}

	static := desktopICE{
		STUN: "198.51.100.7:3478", TURN: "198.51.100.7:35478",
		TURNUser: "static-user", TURNPassword: "static-password",
	}
	staticOptions, err := static.options()
	if err != nil {
		t.Fatal(err)
	}
	controller := &accountDesktopController{api: api, ice: static, options: staticOptions}

	putConfig := func(t *testing.T, revision uint64, ice account.RuntimeICEConfig) {
		t.Helper()
		body, marshalErr := json.Marshal(account.ClientConfigUpdate{Revision: revision, ICE: ice})
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		req, newErr := http.NewRequest(http.MethodPut, srv.URL+"/v1/admin/config", strings.NewReader(string(body)))
		if newErr != nil {
			t.Fatal(newErr)
		}
		req.SetBasicAuth("iceadmin", "ice-admin-password")
		req.Header.Set("Content-Type", "application/json")
		res, doErr := http.DefaultClient.Do(req)
		if doErr != nil {
			t.Fatal(doErr)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("admin config PUT: HTTP %d", res.StatusCode)
		}
	}

	ctx := t.Context()

	// Neither role may silently use embedded or stale endpoints before publication.
	if _, err := controller.resolveICE(ctx, login.Token); err == nil {
		t.Fatal("used local ICE before publication")
	}
	if _, err := controller.resolveGuestICE(ctx); err == nil {
		t.Fatal("guest used local ICE before publication")
	}
	urls := []string{"stun:192.0.2.20:3478", "stun:192.0.2.21:3479"}
	// Published configuration overrides STUN/TURN and replaces the static
	// password with a short-term credential that carries a future expiry.
	putConfig(t, 0, account.RuntimeICEConfig{
		STUN: "203.0.113.9:3478", STUNURLs: urls, TURN: "203.0.113.9:35478",
		TURNEnabled: true, CredentialTTLSeconds: 300,
	})
	got, err := controller.resolveICE(ctx, login.Token)
	if err != nil {
		t.Fatal(err)
	}
	guest, err := controller.resolveGuestICE(ctx)
	if err != nil || !slices.Equal(guest.STUNURLs, urls) || guest.TURN != "" || guest.TURNUser != "" || guest.TURNPassword != "" || !slices.Equal(got.STUNURLs, urls) {
		t.Fatal("published addresses or guest credential isolation differ")
	}
	if got.STUN != "203.0.113.9:3478" || got.TURN != "203.0.113.9:35478" {
		t.Fatalf("published STUN/TURN not applied: %+v", got)
	}
	if got.TURNUser == "" || got.TURNUser == static.TURNUser || got.TURNPassword == "" {
		t.Fatalf("short-term TURN credential missing: user=%q", got.TURNUser)
	}
	expiry, parseErr := strconv.ParseInt(strings.SplitN(got.TURNUser, ":", 2)[0], 10, 64)
	if parseErr != nil {
		t.Fatalf("credential username must start with a unix expiry: %q", got.TURNUser)
	}
	if time.Unix(expiry, 0).Before(time.Now()) {
		t.Fatalf("issued credential already expired: %q", got.TURNUser)
	}

	// A published endpoint must never inherit another endpoint's static credentials.
	got, err = controller.resolveICE(ctx, "not-a-valid-secret")
	if err != nil || got.TURN != "" || got.TURNUser != "" || got.TURNPassword != "" || got.STUN != "203.0.113.9:3478" {
		t.Fatal("credential failure must leave only the published STUN endpoint")
	}

	// Admin disable drops the relay while keeping the published STUN.
	putConfig(t, 1, account.RuntimeICEConfig{STUN: "203.0.113.9:3478", CredentialTTLSeconds: 300})
	got, err = controller.resolveICE(ctx, login.Token)
	if err != nil {
		t.Fatal(err)
	}
	if got.TURN != "" || got.TURNUser != "" || got.TURNPassword != "" {
		t.Fatal("disabled TURN must be dropped")
	}
	guest, err = controller.resolveGuestICE(ctx)
	if err != nil || len(guest.STUNURLs) != 0 || len(got.STUNURLs) != 0 {
		t.Fatal("removed STUN URLs survived a revision change")
	}
	if got.STUN != "203.0.113.9:3478" {
		t.Fatalf("published STUN lost: %+v", got)
	}

	// Relay-only without a usable credential fails closed.
	putConfig(t, 2, account.RuntimeICEConfig{
		RelayOnly: true, TURNEnabled: true, TURN: "203.0.113.9:35478", CredentialTTLSeconds: 300,
	})
	relayController := &accountDesktopController{api: api, ice: desktopICE{RelayOnly: true}, options: nat.ProbeOptions{RelayOnly: true}}
	resolvedRelay, resolveErr := relayController.resolveICE(ctx, login.Token)
	if resolveErr != nil || !resolvedRelay.RelayOnly || resolvedRelay.TURN == "" {
		t.Fatalf("dynamic relay-only resolution failed: %v", resolveErr)
	}
	if _, err := resolvedRelay.options(); err != nil {
		t.Fatalf("resolved relay configuration is invalid: %v", err)
	}
	if _, credErr := relayController.resolveICE(ctx, "not-a-valid-secret"); credErr == nil {
		t.Fatal("relay-only resolution must fail without a usable credential")
	}

	// Development loopback short-circuits to the static options.
	loopController := &accountDesktopController{api: api, ice: desktopICE{LoopbackOnly: true}, options: staticOptions}
	got, err = loopController.resolveICE(ctx, login.Token)
	if err != nil {
		t.Fatal(err)
	}
	if !got.LoopbackOnly {
		t.Fatalf("loopback ICE must short-circuit: %+v", got)
	}
}
