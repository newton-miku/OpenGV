package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"opengv/internal/account"
	"opengv/internal/desktopui"
)

func TestDesktopControlDoesNotPrefetchICE(t *testing.T) {
	for _, tc := range []struct {
		name           string
		view, loopback bool
		gets           int32
		launch         bool
	}{
		{name: "public-control", launch: true},
		{name: "view-still-prefetches", view: true, gets: 1},
		{name: "local-fixture", loopback: true, launch: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gets atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/client-config" && r.Method == http.MethodGet {
					gets.Add(1)
				}
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			defer srv.Close()
			api, err := account.NewClient(srv.URL, true)
			if err != nil {
				t.Fatal(err)
			}
			launched := make(chan desktopChildRequest, 1)
			updates := make(chan func(), 4)
			app := new(desktopui.App)
			policy := desktopICE{LoopbackOnly: tc.loopback, RelayOnly: !tc.loopback}
			d := accountDesktopController{ctx: t.Context(), app: app, api: api, ice: policy,
				update: func(f func()) { updates <- f },
				launch: func(_ context.Context, req desktopChildRequest, _ bool, _ func(desktopWindowState)) error {
					launched <- req
					return nil
				},
			}
			d.openDesktopWindow(desktopChildRequest{Token: account.NewSecret(), Self: "123456789", Target: "234567891", Label: "fixture", ICE: policy, Access: account.DesktopDirectory, ViewOnly: tc.view})
			d.workers.Wait()
			close(updates)
			for apply := range updates {
				apply()
			}
			if got := gets.Load(); got != tc.gets {
				t.Errorf("GET /v1/client-config before child launch = %d, want %d", got, tc.gets)
			}
			if (len(launched) == 1) != tc.launch {
				t.Errorf("child launches = %d, want launch=%t", len(launched), tc.launch)
			}
			select {
			case req := <-launched:
				if req.BrokerICE != !tc.loopback {
					t.Errorf("deferred broker ICE = %t, want %t", req.BrokerICE, !tc.loopback)
				}
				if err := req.validate(); err != nil {
					t.Fatalf("child rejected its launch request: %v", err)
				}
				ice := req.ICE
				if ice.LoopbackOnly != tc.loopback || ice.RelayOnly != !tc.loopback || ice.STUN != "" || ice.TURN != "" || ice.TURNUser != "" || ice.TURNPassword != "" || len(ice.STUNURLs) != 0 {
					t.Error("the normal control launcher sent more than the local ICE policy")
				}
			default:
			}
		})
	}
}
