package main

import (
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

func TestDesktopGrantPeerCloseDuringBrokerCheck(t *testing.T) {
	for _, tc := range []struct {
		name  string
		stall int32
	}{
		{"initial", 1},
		{"renewal", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			viewerKey, err := account.NewViewKey()
			if err != nil {
				t.Fatal(err)
			}
			receiverKey, err := account.NewViewKey()
			if err != nil {
				t.Fatal(err)
			}
			grant := account.DesktopInvitation{Mode: account.DesktopAsk, Access: account.DesktopDirectory, Admitted: true, ViewInvitation: account.ViewInvitation{
				ID: account.NewSecret(), State: account.ViewAccepted, ExpiresAt: time.Now().Add(time.Minute),
				Viewer:    account.ViewDevice{ID: "100000001", Name: "Fixture controller"},
				Receiver:  account.ViewDevice{ID: "100000002", Name: "Fixture receiver"},
				ViewerKey: viewerKey.Public(), ReceiverKey: receiverKey.Public(),
			}}
			stalled, aborted := make(chan struct{}), make(chan struct{})
			var checks atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/v1/desktop/invitations/"+grant.ID {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				if checks.Add(1) == tc.stall {
					close(stalled)
					select {
					case <-r.Context().Done():
						close(aborted)
					case <-ctx.Done():
					}
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(grant)
			}))
			t.Cleanup(srv.Close)
			api, err := account.NewClient(srv.URL, true)
			if err != nil {
				t.Fatal(err)
			}
			peer, err := nat.NewDesktopPeer(nat.ProbeKey{1}, true, nat.ProbeOptions{LoopbackOnly: true})
			if err != nil {
				t.Fatal(err)
			}
			defer peer.Close()

			var served atomic.Bool
			ended := make(chan error, 1)
			go func() {
				ended <- useDesktopGrant(ctx, api, account.NewSecret(), grant, peer, func(link context.Context, _ account.DesktopInvitation) error {
					served.Store(true)
					<-link.Done()
					return link.Err()
				})
			}()
			awaitDesktopFixture(t, ctx, stalled, "broker check did not start")
			// Both the bridge and the request must end before the broker's own timeout.
			shutdown, stop := context.WithTimeout(ctx, 2*time.Second)
			defer stop()
			peer.Close()
			if err := awaitDesktopFixture(t, shutdown, ended, "end after peer closure"); !errors.Is(err, nat.ErrDesktopClosed) {
				t.Fatalf("end after peer closure = %v; want %v", err, nat.ErrDesktopClosed)
			}
			awaitDesktopFixture(t, shutdown, aborted, "in-flight grant check was not canceled")
			if got, want := served.Load(), tc.stall > 1; got != want {
				t.Fatalf("bridge started = %t; want %t", got, want)
			}
			if got := checks.Load(); got != tc.stall {
				t.Fatalf("broker checks = %d; want %d", got, tc.stall)
			}
		})
	}
}
