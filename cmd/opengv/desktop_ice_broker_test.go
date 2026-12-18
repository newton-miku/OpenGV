package main

import (
	"bytes"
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
	"opengv/internal/nat"
)

type consentICEBroker struct {
	url              string
	api              *account.Client
	sender, receiver account.LoginResult
	gets, posts      atomic.Int32
	offers           atomic.Int32
	polls            chan struct{}
}

func startConsentICEBroker(t *testing.T, ice account.RuntimeICEConfig, independent bool, onManifest http.HandlerFunc) *consentICEBroker {
	t.Helper()
	return setupConsentICEBroker(t, ice, independent, false, onManifest)
}

func setupConsentICEBroker(t *testing.T, ice account.RuntimeICEConfig, independent, guest bool, onManifest http.HandlerFunc) *consentICEBroker {
	t.Helper()
	const admin, adminPassword = "fixture-admin", "local-only-fixture-admin-password"
	db, err := account.OpenServer(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if guest {
		if err := db.EnableGuestDesktop(); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.ConfigureAdmin(admin, adminPassword, []byte(account.NewSecret())); err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(account.ClientConfigUpdate{ICE: ice})
	if err != nil {
		t.Fatal(err)
	}
	pub := httptest.NewRequest(http.MethodPut, "/v1/admin/config", bytes.NewReader(body))
	pub.Header.Set("Content-Type", "application/json")
	pub.SetBasicAuth(admin, adminPassword)
	published := httptest.NewRecorder()
	db.ServeHTTP(published, pub)
	if published.Code != http.StatusOK {
		t.Fatalf("publish local manifest: HTTP %d", published.Code)
	}
	f := &consentICEBroker{polls: make(chan struct{}, 2)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/client-config":
			f.gets.Add(1)
			if onManifest != nil {
				onManifest(w, r)
				return
			}
		case r.Method == http.MethodPost && r.URL.Path == "/v1/ice/credentials":
			f.posts.Add(1)
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/v1/desktop/invitations/") && strings.HasSuffix(r.URL.Path, "/signal/offer"):
			f.offers.Add(1)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/desktop/invitations/"):
			if account.ValidSecret(strings.TrimPrefix(r.URL.Path, "/v1/desktop/invitations/")) {
				select {
				case f.polls <- struct{}{}:
				default:
				}
			}
		}
		db.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	f.url = srv.URL
	f.api, err = account.NewClient(f.url, true)
	if err != nil {
		t.Fatal(err)
	}
	user, password := "consentfixture", account.NewSecret()
	if err := db.AddUser(user, password); err != nil {
		t.Fatal(err)
	}
	login := func(user, password, device string) account.LoginResult {
		t.Helper()
		result, err := f.api.Login(t.Context(), account.LoginRequest{Username: user, Password: password,
			Installation: account.NewSecret(), DeviceName: device})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	f.sender = login(user, password, "Fixture controller")
	if guest {
		return f
	}
	if independent {
		user, password = "consentreceiver", account.NewSecret()
		if err := db.AddUser(user, password); err != nil {
			t.Fatal(err)
		}
	}
	f.receiver = login(user, password, "Fixture receiver")
	return f
}

func TestDesktopBrokerICEAfterConsent(t *testing.T) {
	for _, kind := range []string{"approved", "declined", "cancel-pending", "cancel-fetch", "config-unavailable"} {
		t.Run(kind, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			started := make(chan struct{}, 1)
			var onManifest http.HandlerFunc
			if kind == "cancel-fetch" || kind == "config-unavailable" {
				onManifest = func(w http.ResponseWriter, r *http.Request) {
					if kind == "cancel-fetch" {
						select {
						case started <- struct{}{}:
						default:
						}
						<-r.Context().Done()
						return
					}
					w.WriteHeader(http.StatusServiceUnavailable)
				}
			}
			// Use the actual signed credentials endpoint, but stop before any
			// candidates are gathered; no TURN listener is needed in this test.
			const address = "127.0.0.1:3478"
			f := startConsentICEBroker(t, account.RuntimeICEConfig{TURN: address, TURNEnabled: true, CredentialTTLSeconds: 60}, false, onManifest)
			if err := f.api.SetDesktopReceiver(ctx, f.receiver.Token, account.DesktopAsk); err != nil {
				t.Fatal(err)
			}
			req := desktopChildRequest{Token: f.sender.Token, Self: f.sender.Snapshot.DeviceID,
				Target: f.receiver.Snapshot.DeviceID, Label: "Fixture receiver", BrokerICE: true,
				ICE: desktopICE{RelayOnly: true}, Access: account.DesktopDirectory}
			if err := req.validate(); err != nil {
				t.Fatal(err)
			}
			var got nat.ProbeOptions
			var ran atomic.Bool
			done := make(chan error, 1)
			go func() {
				done <- connectDesktopWithICE(ctx, f.api, req.Token, req.Self, req.Target, func(setup context.Context) (nat.ProbeOptions, error) {
					options, err := req.controlICE(setup, f.api)
					if err == nil {
						got = options
						cancel()
					}
					return options, err
				}, req.Access, "", func(string) {}, func(context.Context, account.DesktopInvitation, *nat.DesktopPeer) error {
					ran.Store(true)
					return errors.New("fixture reached media without an admission")
				})
			}()
			awaitDesktopFixture(t, ctx, f.polls, "first poll with decision pending")
			awaitDesktopFixture(t, ctx, f.polls, "second poll with decision pending")
			if f.gets.Load() != 0 || f.posts.Load() != 0 {
				t.Fatalf("controller fetched ICE before decision: GET=%d POST=%d", f.gets.Load(), f.posts.Load())
			}
			inbox, err := f.api.IncomingDesktopInvitations(ctx, f.receiver.Token)
			if err != nil || len(inbox) != 1 || inbox[0].State != account.ViewPending {
				t.Fatalf("expected one pending invitation: count=%d err=%v", len(inbox), err)
			}
			want, wantReason := error(context.Canceled), sessionEndReason("")
			var gets, posts int32
			switch kind {
			case "cancel-pending":
				cancel()
			case "declined":
				if _, err := f.api.DecideDesktopInvitation(ctx, f.receiver.Token, inbox[0].ID, false, nil); err != nil {
					t.Fatal(err)
				}
				want = errDesktopDeclined
			default:
				key, err := account.NewViewKey()
				if err != nil {
					t.Fatal(err)
				}
				if _, err := f.api.DecideDesktopInvitation(ctx, f.receiver.Token, inbox[0].ID, true, key); err != nil {
					t.Fatal(err)
				}
				gets = 1
				switch kind {
				case "approved":
					posts = 1
				case "cancel-fetch":
					awaitDesktopFixture(t, ctx, started, "accepted invitation fetching the manifest")
					cancel()
				case "config-unavailable":
					want, wantReason = nil, sessionEndICEConfigFailed
				}
			}
			err = awaitDesktopFixture(t, t.Context(), done, "controller handshake termination")
			if (want != nil && !errors.Is(err, want)) || desktopEndBeforeRender(err) != wantReason {
				t.Errorf("handshake ended with %v, category %q; want cause %v, category %q", err, desktopEndBeforeRender(err), want, wantReason)
			}
			if f.gets.Load() != gets || f.posts.Load() != posts || ran.Load() {
				t.Errorf("GET=%d POST=%d media=%t, want %d/%d/false", f.gets.Load(), f.posts.Load(), ran.Load(), gets, posts)
			}
			if kind == "approved" && (!got.RelayOnly || got.LoopbackOnly || len(got.ICEServers) != 1 ||
				len(got.ICEServers[0].URLs) != 1 || got.ICEServers[0].URLs[0] != "turn:"+address+"?transport=udp" ||
				got.ICEServers[0].Username == "" || got.ICEServers[0].Credential == "") {
				t.Error("the accepted session did not obtain the published relay with freshly signed credentials")
			}
		})
	}
}
