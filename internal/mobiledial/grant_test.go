package mobiledial

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"opengv/internal/account"
	"opengv/internal/nat"
)

// Exercise the same accepted -> ICE/DTLS -> receiver admit sequence as the
// desktop. Only the admitted HTTP response is shaped by this loopback fixture
// to model a short lease, a delayed poll or an account policy response.
func TestAdmittedLeaseBoundary(t *testing.T) {
	for _, mode := range []string{"expiry-stalled", "expiry-no-extension", "shortened", "initial-signout", "poll-signout", "initial-policy", "poll-policy"} {
		t.Run(mode, func(t *testing.T) {
			f := broker(t, "same", account.RuntimeICEConfig{CredentialTTLSeconds: 60})
			ctx, stop := context.WithTimeout(t.Context(), 9*time.Second)
			var workers sync.WaitGroup
			defer func() { stop(); workers.Wait() }()
			var lookups atomic.Int32
			var leasedUntil atomic.Int64
			viewer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				id, ok := strings.CutPrefix(r.URL.Path, "/v1/desktop/invitations/")
				if !ok || r.Method != http.MethodGet || !account.ValidSecret(id) {
					f.db.ServeHTTP(w, r)
					return
				}
				rec := httptest.NewRecorder()
				f.db.ServeHTTP(rec, r)
				var v account.DesktopInvitation
				if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &v) != nil || !v.Admitted {
					w.WriteHeader(rec.Code)
					_, _ = w.Write(rec.Body.Bytes())
					return
				}
				n := lookups.Add(1)
				if (n == 1 && strings.HasPrefix(mode, "initial-")) || (n == 2 && strings.HasPrefix(mode, "poll-")) {
					if strings.HasSuffix(mode, "-policy") {
						w.Header().Set("X-OpenGV-Policy", "blocked")
						w.WriteHeader(http.StatusForbidden)
					} else {
						if err := f.api.Logout(r.Context(), f.viewer.token); err != nil {
							t.Error("fixture could not terminate viewer login")
						}
						f.db.ServeHTTP(w, r) // real unauthorized response for this login
					}
					return
				}
				if n == 1 {
					if strings.HasPrefix(mode, "expiry-") {
						v.ExpiresAt = time.Now().Add(grantPoll + 500*time.Millisecond)
					}
					leasedUntil.Store(v.ExpiresAt.UnixNano())
				} else if n == 2 {
					switch mode {
					case "expiry-stalled":
						<-r.Context().Done()
						return
					case "shortened":
						v.ExpiresAt = v.ExpiresAt.Add(-time.Minute)
						// expiry-no-extension returns the original, longer broker expiry.
					}
				}
				_ = json.NewEncoder(w).Encode(v)
			}))
			t.Cleanup(viewer.Close)
			api, err := account.NewClient(viewer.URL, true)
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			var called, deadlineBound atomic.Bool
			var stoppedAt atomic.Int64
			workers.Go(func() {
				done <- run(ctx, api, f.viewer.token, f.viewer.id, f.receiver.id, "directory", "", nil,
					func(life context.Context, peer *nat.DesktopPeer) error {
						called.Store(true)
						d, ok := life.Deadline()
						deadlineBound.Store(ok && d.UnixNano() == leasedUntil.Load())
						<-life.Done()
						<-peer.Done()
						stoppedAt.Store(time.Now().UnixNano())
						return errors.New("fixture application teardown error")
					}, loopbackICE)
			})
			v := f.incoming(t, ctx)
			remote := f.answer(t, ctx, v)
			if err := remote.Grant(ctx, func(c context.Context) error {
				_, err := f.api.AdmitDesktopInvitation(c, f.receiver.token, v.ID)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			want := error(ErrRevoked)
			if strings.HasSuffix(mode, "-signout") {
				want = account.ErrSession
			} else if strings.HasSuffix(mode, "-policy") {
				want = account.ErrPolicyBlocked
			}
			got := await(t, ctx, done)
			if !errors.Is(got, want) || called.Load() == strings.HasPrefix(mode, "initial-") {
				t.Fatalf("grant outcome = %v; want %v, callback = %t", got, want, called.Load())
			}
			if strings.HasPrefix(mode, "expiry-") && (!deadlineBound.Load() || stoppedAt.Load() > leasedUntil.Load()+int64(time.Second)) {
				t.Fatal("callback/peer outlived known admission deadline or never received its bound context")
			}
		})
	}
}
