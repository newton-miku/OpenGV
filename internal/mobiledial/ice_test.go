package mobiledial

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"opengv/internal/account"
)

// stop before candidate gathering: this verifies real REST issuance and
// publication races, not an Internet route or a working relay allocation.
func TestPublishedICEPolicy(t *testing.T) {
	for _, mode := range []string{"relay-only", "rotate", "disable", "unstable", "disable-without-publication",
		"optional-outage", "required-outage", "unknown-session", "invalid-destination"} {
		t.Run(mode, func(t *testing.T) {
			first := account.RuntimeICEConfig{STUN: "127.0.0.1:3478", TURN: "127.0.0.1:3479", TURNEnabled: true, CredentialTTLSeconds: 60,
				STUNURLs: []string{"stun:127.0.0.1:3478", "stun:127.0.0.1:3480"}}
			first.RelayOnly = mode == "relay-only" || mode == "required-outage"
			if mode == "invalid-destination" {
				first.STUN = "0.0.0.0:3478"
			}
			f := broker(t, "same", first)
			var manifests, posts atomic.Int32
			next := account.RuntimeICEConfig{STUN: "127.0.0.1:4480", TURN: "127.0.0.1:4481", TURNEnabled: mode != "disable", CredentialTTLSeconds: 60}
			listener := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/client-config":
					manifests.Add(1)
				case "/v1/ice/credentials":
					n := posts.Add(1)
					switch {
					case mode == "unstable" || (n == 1 && (mode == "rotate" || mode == "disable")):
						if err := publish(f.db, uint64(n), next); err != nil {
							t.Error(err)
							w.WriteHeader(http.StatusInternalServerError)
							return
						}
					case mode == "optional-outage" || mode == "required-outage":
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					case mode == "disable-without-publication":
						w.WriteHeader(http.StatusConflict)
						return
					}
				}
				f.db.ServeHTTP(w, r)
			}))
			defer listener.Close()
			api, err := account.NewClient(listener.URL, true)
			if err != nil {
				t.Fatal(err)
			}
			token := f.viewer.token
			if mode == "unknown-session" {
				token = account.NewSecret()
			}
			out, err := resolveICE(t.Context(), api, token)
			var want error
			gets, issues := int32(1), int32(1)
			wantSTUN := first.STUNURLs
			wantRelay := ""
			switch mode {
			case "relay-only":
				wantSTUN, wantRelay = nil, first.TURN
			case "rotate", "disable":
				gets, wantSTUN = 2, []string{"stun:" + next.STUN}
				if mode == "rotate" {
					issues, wantRelay = 2, next.TURN
				}
			case "unstable":
				gets, issues, want = 2, 2, ErrICE
			case "disable-without-publication":
				gets, want = 2, ErrICE
			case "required-outage":
				want = account.ErrService
			case "unknown-session":
				want = account.ErrSession
			case "invalid-destination":
				issues, want = 0, ErrICE
			}
			if !errors.Is(err, want) || gets != manifests.Load() || issues != posts.Load() {
				t.Fatalf("result = %v (want %v), manifest GET = %d/%d, credential POST = %d/%d", err, want, manifests.Load(), gets, posts.Load(), issues)
			}
			if err != nil {
				if len(out.ICEServers) != 0 {
					t.Fatal("invalid policy leaked partial ICE options")
				}
				return
			}
			servers := out.ICEServers
			if out.RelayOnly != first.RelayOnly {
				t.Fatal("relay-only downgrade")
			}
			if len(wantSTUN) != 0 {
				if len(servers) == 0 || !slices.Equal(servers[0].URLs, wantSTUN) || servers[0].Username != "" || servers[0].Credential != nil {
					t.Fatal("STUN options did not match latest manifest")
				}
				servers = servers[1:]
			}
			if wantRelay == "" {
				if len(servers) != 0 {
					t.Fatal("unexpected relay after disable/outage")
				}
				return
			}
			if len(servers) != 1 || !slices.Equal(servers[0].URLs, []string{"turn:" + wantRelay + "?transport=udp"}) ||
				!strings.Contains(servers[0].Username, ":fixture-viewer:"+f.viewer.id+":") || servers[0].Credential == nil || servers[0].Credential == "" {
				t.Fatal("missing fresh, signed, viewer-scoped TURN credential for the latest manifest")
			}
		})
	}
}
