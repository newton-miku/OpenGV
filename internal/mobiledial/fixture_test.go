package mobiledial

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"opengv/internal/account"
	"opengv/internal/nat"
)

type endpoint struct {
	id, token string
}

type brokerFixture struct {
	db        *account.Server
	api       *account.Client
	viewer    endpoint
	receiver  endpoint
	idKey     *account.ViewKey
	manifests atomic.Int32
	turnPosts atomic.Int32
}

const fixtureAdmin, fixtureAdminPass = "fixture-admin", "local-only-fixture-admin"

// publish exercises the real isolated admin CAS operation. It is safe to call
// inside a fixture HTTP handler; report publication errors to the test client.
func publish(db *account.Server, revision uint64, ice account.RuntimeICEConfig) error {
	body, err := json.Marshal(account.ClientConfigUpdate{Revision: revision, ICE: ice})
	if err != nil {
		return err
	}
	req := httptest.NewRequest(http.MethodPut, "/v1/admin/config", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.SetBasicAuth(fixtureAdmin, fixtureAdminPass)
	rec := httptest.NewRecorder()
	db.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		return errors.New("fixture config publication rejected")
	}
	return nil
}

func broker(t *testing.T, owner string, ice account.RuntimeICEConfig) *brokerFixture {
	t.Helper()
	db, err := account.OpenServer(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.ConfigureAdmin(fixtureAdmin, fixtureAdminPass, []byte(account.NewSecret())); err != nil {
		t.Fatal(err)
	}
	if owner == "guest" {
		if err := db.EnableGuestDesktop(); err != nil {
			t.Fatal(err)
		}
	}
	if err := publish(db, 0, ice); err != nil {
		t.Fatal(err)
	}
	f := &brokerFixture{db: db}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/client-config":
			f.manifests.Add(1)
		case "/v1/ice/credentials":
			f.turnPosts.Add(1)
		}
		db.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	f.api, err = account.NewClient(srv.URL, true)
	if err != nil {
		t.Fatal(err)
	}
	login := func(user, password, name string) endpoint {
		v, err := f.api.Login(t.Context(), account.LoginRequest{Username: user, Password: password,
			Installation: account.NewSecret(), DeviceName: name})
		if err != nil {
			t.Fatal(err)
		}
		return endpoint{v.Snapshot.DeviceID, v.Token}
	}
	viewerPass := account.NewSecret()
	if err := db.AddUser("fixture-viewer", viewerPass); err != nil {
		t.Fatal(err)
	}
	f.viewer = login("fixture-viewer", viewerPass, "Fixture controller")
	f.idKey, err = account.NewViewKey()
	if err != nil {
		t.Fatal(err)
	}
	switch owner {
	case "same":
		f.receiver = login("fixture-viewer", viewerPass, "Fixture receiver")
	case "other":
		pw := account.NewSecret()
		if err := db.AddUser("fixture-receiver", pw); err != nil {
			t.Fatal(err)
		}
		f.receiver = login("fixture-receiver", pw, "Fixture receiver")
	case "guest":
		g, err := f.api.OpenGuestDesktopReceiver(t.Context(), f.idKey)
		if err != nil {
			t.Fatal(err)
		}
		f.receiver = endpoint{g.DeviceID, g.Token}
	default:
		t.Fatal("unexpected fixture receiver role")
	}
	if owner != "guest" {
		if err := f.api.SetDesktopIDReceiver(t.Context(), f.receiver.token, account.DesktopTrusted, f.idKey); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

// Keep the production published-manifest path and only restrict eligible
// candidate addresses. No external STUN/TURN or physical interface is used.
func loopbackICE(ctx context.Context, api *account.Client, token string) (nat.ProbeOptions, error) {
	out, err := resolveICE(ctx, api, token)
	if len(out.ICEServers) != 0 || out.RelayOnly {
		return nat.ProbeOptions{}, errors.New("loopback fixture requires host candidates only")
	}
	out.LoopbackOnly = true
	return out, err
}

func (f *brokerFixture) incoming(t *testing.T, ctx context.Context) account.DesktopInvitation {
	t.Helper()
	for {
		rows, err := f.api.IncomingDesktopInvitations(ctx, f.receiver.token)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) == 1 {
			return rows[0]
		}
		if err := wait(ctx, 10*time.Millisecond); err != nil {
			t.Fatal("no receiver-only pending invitation")
		}
	}
}

// answer validates the encrypted offer and performs the PC receiver sequence
// with real ICE/DTLS/SCTP. The test decides explicitly when to grant/admit.
func (f *brokerFixture) answer(t *testing.T, ctx context.Context, invite account.DesktopInvitation) *nat.DesktopPeer {
	t.Helper()
	key, err := account.NewViewKey()
	if err != nil {
		t.Fatal(err)
	}
	accepted, err := f.api.DecideDesktopInvitation(ctx, f.receiver.token, invite.ID, true, key)
	if err != nil || !samePair(accepted, invite) || accepted.Admitted || accepted.ReceiverKey != key.Public() {
		t.Fatalf("fixture receiver decision: %v", err)
	}
	secret, err := key.DeriveDesktop(accepted)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(secret[:])
	offer, err := awaitSignal(ctx, f.api, f.receiver.token, invite.ID, account.ViewOffer)
	if err != nil {
		t.Fatal(err)
	}
	if err := nat.ValidateDesktopOffer(nat.ProbeKey(secret), offer, false); err != nil {
		t.Fatal(err)
	}
	p, err := nat.NewDesktopPeer(nat.ProbeKey(secret), false, nat.ProbeOptions{LoopbackOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	answer, err := p.Answer(ctx, offer)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.api.PublishDesktopSignal(ctx, f.receiver.token, invite.ID, account.ViewAnswer, answer); err != nil {
		t.Fatal(err)
	}
	return p
}
