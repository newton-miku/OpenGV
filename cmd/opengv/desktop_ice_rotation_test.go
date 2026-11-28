package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"opengv/internal/account"
)

// The local broker publishes a configuration at the boundary between the
// client's GET and authenticated POST. No real STUN/TURN endpoints are used.
func TestDesktopICEResolutionDuringPublication(t *testing.T) {
	initial := account.RuntimeICEConfig{
		STUN: "192.0.2.1:3478", STUNURLs: []string{"stun:192.0.2.2:3478"},
		TURN: "192.0.2.1:35478", TURNEnabled: true, CredentialTTLSeconds: 300,
	}
	replacement := account.RuntimeICEConfig{
		STUN: "198.51.100.1:3478", STUNURLs: []string{"stun:198.51.100.2:3478", "stun:198.51.100.3:3478"},
		TURN: "198.51.100.1:35478", TURNEnabled: true, CredentialTTLSeconds: 300,
	}
	sameTURN := replacement
	sameTURN.TURN = initial.TURN
	direct := replacement
	direct.TURN, direct.TURNEnabled = "", false

	for _, tc := range []struct {
		name          string
		publications  []account.RuntimeICEConfig
		forceRelay    bool
		staleManifest bool
		cancel        bool
		wantError     bool
		gets, posts   int32
	}{
		{name: "endpoint-rotation", publications: []account.RuntimeICEConfig{replacement}, gets: 2, posts: 2},
		{name: "same-endpoint-new-stun", publications: []account.RuntimeICEConfig{sameTURN}, gets: 2, posts: 2},
		{name: "relay-disabled", publications: []account.RuntimeICEConfig{direct}, gets: 2, posts: 1},
		{name: "relay-required-but-disabled", publications: []account.RuntimeICEConfig{direct}, forceRelay: true, wantError: true, gets: 2, posts: 1},
		{name: "keeps-changing", publications: []account.RuntimeICEConfig{replacement, initial}, wantError: true, gets: 2, posts: 2},
		{name: "older-manifest-after-new-credential", publications: []account.RuntimeICEConfig{replacement}, staleManifest: true, wantError: true, gets: 2, posts: 1},
		{name: "canceled-during-credential-request", publications: []account.RuntimeICEConfig{replacement}, cancel: true, wantError: true, gets: 1, posts: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const admin, adminPassword = "rotationadmin", "local-test-admin-password"
			db, err := account.OpenServer(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = db.Close() })
			if err := db.ConfigureAdmin(admin, adminPassword, []byte(strings.Repeat("k", 32))); err != nil {
				t.Fatal(err)
			}
			const user = "rotationfixture"
			password := account.NewSecret()
			if err := db.AddUser(user, password); err != nil {
				t.Fatal(err)
			}
			publish := func(rev uint64, ice account.RuntimeICEConfig) int {
				body, err := json.Marshal(account.ClientConfigUpdate{Revision: rev, ICE: ice})
				if err != nil {
					return http.StatusInternalServerError
				}
				req := httptest.NewRequest(http.MethodPut, "/v1/admin/config", bytes.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				req.SetBasicAuth(admin, adminPassword)
				rec := httptest.NewRecorder()
				db.ServeHTTP(rec, req)
				return rec.Code
			}
			if status := publish(0, initial); status != http.StatusOK {
				t.Fatalf("publish initial manifest: HTTP %d", status)
			}
			cached := httptest.NewRecorder()
			db.ServeHTTP(cached, httptest.NewRequest(http.MethodGet, "/v1/client-config", nil))
			if cached.Code != http.StatusOK {
				t.Fatalf("capture previous manifest: HTTP %d", cached.Code)
			}
			oldManifest := bytes.Clone(cached.Body.Bytes())
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			var gets, posts atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/client-config":
					gets.Add(1)
					if tc.staleManifest {
						w.Header().Set("Content-Type", "application/json")
						_, _ = w.Write(oldManifest)
						return
					}
				case "/v1/ice/credentials":
					i := posts.Add(1)
					if int(i) <= len(tc.publications) {
						if status := publish(uint64(i), tc.publications[i-1]); status != http.StatusOK {
							t.Errorf("publish during request %d: HTTP %d", i, status)
							w.WriteHeader(http.StatusInternalServerError)
							return
						}
					}
					if tc.cancel {
						cancel()
					}
				}
				db.ServeHTTP(w, r)
			}))
			t.Cleanup(srv.Close)
			api, err := account.NewClient(srv.URL, true)
			if err != nil {
				t.Fatal(err)
			}
			login, err := api.Login(ctx, account.LoginRequest{Username: user, Password: password,
				Installation: account.NewSecret(), DeviceName: "rotation fixture"})
			if err != nil {
				t.Fatal(err)
			}
			d := accountDesktopController{api: api, ice: desktopICE{RelayOnly: tc.forceRelay}}
			got, err := d.resolveICE(ctx, login.Token)
			if gets.Load() != tc.gets || posts.Load() != tc.posts {
				t.Errorf("requests: GET=%d POST=%d, want %d/%d", gets.Load(), posts.Load(), tc.gets, tc.posts)
			}
			if tc.wantError {
				if err == nil || got.STUN != "" || len(got.STUNURLs) != 0 || got.TURN != "" || got.TURNUser != "" || got.TURNPassword != "" {
					t.Error("inconsistent or canceled publication returned usable ICE options")
				}
				if tc.cancel && !errors.Is(err, context.Canceled) {
					t.Errorf("canceled resolution: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolve after one update: %v", err)
			}
			want := tc.publications[0]
			if got.STUN != want.STUN || !slices.Equal(got.STUNURLs, want.STUNURLs) || got.TURN != want.TURN || got.RelayOnly != want.RelayOnly {
				t.Error("resolved options do not match the newly published manifest")
			}
			if (got.TURNUser != "") != want.TURNEnabled || (got.TURNPassword != "") != want.TURNEnabled {
				t.Error("relay credential presence does not match the new policy")
			}
		})
	}
}
