package account

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestDesktopIDViewerGuard(t *testing.T) {
	for _, scenario := range []string{"different-viewer", "different-sender-key", "unconfirmed-id", "proof-rejected", "proof-canceled", "confirm-canceled", "confirm-recheck-unavailable"} {
		t.Run(scenario, func(t *testing.T) {
			db, setup, _ := setupViewDirectory(t)
			viewer := testLogin(t, setup, "alice", NewSecret(), "Fixture viewer")
			receiver := testLogin(t, setup, "bob", NewSecret(), "Fixture receiver")
			sk, rk := newTestViewKey(t), newTestViewKey(t)
			if err := setup.SetDesktopIDReceiver(t.Context(), receiver.Token, DesktopAsk, rk); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var gets, puts, deletes atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodPost && r.URL.Path == desktopPrefix+"id-invitations":
					rec := httptest.NewRecorder()
					db.ServeHTTP(rec, r)
					var v DesktopInvitation
					if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &v) != nil {
						http.Error(w, "fixture could not create invitation", http.StatusInternalServerError)
						return
					}
					switch scenario {
					case "different-viewer":
						v.Viewer.ID = "999999999"
					case "different-sender-key":
						v.SenderKey = rk.Public()
					case "unconfirmed-id":
						v.ID = NewSecret()
					}
					_ = json.NewEncoder(w).Encode(v)
				case r.Method == http.MethodGet && strings.HasPrefix(scenario, "confirm-"):
					if gets.Add(1) == 1 {
						cancel()
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					}
					if scenario == "confirm-recheck-unavailable" {
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					}
					db.ServeHTTP(w, r)
				case r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/device-proof"):
					puts.Add(1)
					if scenario == "proof-canceled" {
						cancel()
					}
					w.WriteHeader(http.StatusServiceUnavailable)
				default:
					if r.Method == http.MethodDelete {
						deletes.Add(1)
					}
					db.ServeHTTP(w, r)
				}
			}))
			defer srv.Close()
			client, err := NewClient(srv.URL, true)
			if err != nil {
				t.Fatal(err)
			}
			const fixturePassword = "receiver-only-fixture"
			v, err := client.CreateDesktopIDInvitation(ctx, viewer.Token, viewer.Snapshot.DeviceID, receiver.Snapshot.DeviceID, sk, fixturePassword)
			if v != nil || err == nil {
				t.Fatal("invalid response or failed proof returned an invitation")
			}
			wantPuts, wantDeletes := int32(0), int32(0)
			if strings.HasPrefix(scenario, "proof-") {
				wantPuts, wantDeletes = 1, 1
			} else if scenario == "confirm-canceled" {
				wantDeletes = 1
			}
			if wantDeletes != 0 {
				// A canceled, confirmed invitation must no longer occupy the pair.
				_, err := setup.CreateDesktopIDInvitation(t.Context(), viewer.Token, viewer.Snapshot.DeviceID, receiver.Snapshot.DeviceID, sk, fixturePassword)
				if err != nil {
					t.Fatalf("canceled request occupied the pair: %v", err)
				}
			}
			if puts.Load() != wantPuts || deletes.Load() != wantDeletes {
				t.Fatalf("proof PUTs = %d/%d, invitation DELETEs = %d/%d", puts.Load(), wantPuts, deletes.Load(), wantDeletes)
			}
		})
	}
}
