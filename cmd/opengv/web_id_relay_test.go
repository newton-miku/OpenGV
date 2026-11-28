package main

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"sync"
	"testing"
	"time"

	"opengv/internal/account"
)

func TestWebIDRelayOwnership(t *testing.T) {
	var w webIDRelay
	now := time.Now()
	old, cur := new(int), new(int)
	w.publish(old, "#a", now.Add(time.Minute))
	w.publish(cur, "#b", now.Add(time.Minute))
	w.retire(old) // late teardown of a replaced round
	if f, ok := w.live(now); !ok || f != "#b" {
		t.Fatal("old round withdrew its replacement")
	}
	if _, ok := w.live(now.Add(2 * time.Minute)); ok {
		t.Fatal("expired invite still answered")
	}
	w.retire(cur)
	if _, ok := w.live(now); ok {
		t.Fatal("retired invite still answered")
	}
}

func testInviteFragment(t *testing.T) string {
	t.Helper()
	part := func(n int) string {
		b := make([]byte, n)
		if _, err := rand.Read(b); err != nil {
			t.Fatal(err)
		}
		return base64.RawURLEncoding.EncodeToString(b)
	}
	return "#r=" + part(16) + "&t=" + part(32) + "&k=" + part(32)
}

// A browser that only knows the device ID receives the live invite fragment,
// sealed to its own key; without a live invite it is declined.
func TestDesktopReceiverAnswersWebID(t *testing.T) {
	t.Setenv("OGV_DESKTOP_TEST_SERVER", "")
	_, api, _, b, _ := setupDesktopAppFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	var workers sync.WaitGroup
	defer func() { cancel(); workers.Wait() }()
	relay := &webIDRelay{}
	fragment := testInviteFragment(t)
	owner := new(int)
	relay.publish(owner, fragment, time.Now().Add(time.Minute))
	updates := make(chan desktopReceiverState, 32)
	r := &desktopReceiver{api: api, login: desktopLogin{b.Token, b.Snapshot.DeviceID}, mode: account.DesktopAsk,
		decisions: make(chan desktopDecision, 1), webID: relay}
	workers.Go(func() {
		_ = r.run(ctx, func(s desktopReceiverState, _ chan struct{}) {
			select {
			case updates <- s:
			default:
			}
		})
	})
	select {
	case <-updates:
	case <-ctx.Done():
		t.Fatal("receiver did not register")
	}
	ask := func() (*ecdh.PrivateKey, account.WebIDTicket, account.WebIDPollResult) {
		viewer, err := ecdh.P256().GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		id, err := api.RequestWebID(ctx, b.Snapshot.DeviceID, viewer.PublicKey())
		if err != nil {
			t.Fatal(err)
		}
		for ctx.Err() == nil {
			st, err := api.WebIDStatus(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if st.State != account.WebIDWaiting {
				return viewer, id, st
			}
			time.Sleep(1100 * time.Millisecond) // browsers poll at most once per second
		}
		t.Fatal("browser request was never answered")
		return nil, account.WebIDTicket{}, account.WebIDPollResult{}
	}
	viewer, id, st := ask()
	if st.State != account.WebIDReady || st.Envelope == nil {
		t.Fatalf("live invite answered with %q", st.State)
	}
	if got, err := account.OpenWebIDEnvelope(viewer, b.Snapshot.DeviceID, id.RequestID, *st.Envelope); err != nil || got != fragment {
		t.Fatal("browser could not open the live invite", err)
	}
	relay.retire(owner)
	if _, _, st := ask(); st.State != account.WebIDUnavailable {
		t.Fatalf("request without a live invite answered with %q", st.State)
	}
}
