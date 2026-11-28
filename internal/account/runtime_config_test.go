package account

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestRuntimeICEUpgradeAndRollback(t *testing.T) {
	dir := t.TempDir()
	// Match the pre-list schema, using documentation-only addresses. This is
	// deliberately not marshaled through the current RuntimeICEConfig type.
	legacy := []byte("{\"revision\":1,\"updatedAt\":\"2026-11-01T12:00:00Z\",\"ice\":{\"stun\":\"192.0.2.10:3478\",\"turn\":\"192.0.2.10:35478\",\"turnEnabled\":true,\"relayOnly\":false,\"credentialTTLSeconds\":300}}\n")
	if err := os.WriteFile(filepath.Join(dir, "client-config.json"), legacy, 0o600); err != nil {
		t.Fatal(err)
	}
	const admin, adminPassword = "fixture-admin", "fixture-only password"
	turnSecret := strings.Repeat("k", 32)
	start := func() (*Server, *httptest.Server, *Client) {
		t.Helper()
		db, err := OpenServer(dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		if err := db.ConfigureAdmin(admin, adminPassword, []byte(turnSecret)); err != nil {
			t.Fatal(err)
		}
		h := httptest.NewTLSServer(db)
		t.Cleanup(h.Close)
		c, err := NewClient(h.URL, false)
		if err != nil {
			t.Fatal(err)
		}
		c.http.Transport = h.Client().Transport
		return db, h, c
	}
	check := func(h *httptest.Server, revision uint64, ice RuntimeICEConfig) {
		t.Helper()
		res, err := h.Client().Get(h.URL + "/v1/client-config")
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, err := io.ReadAll(io.LimitReader(res.Body, maxRuntimeConfigSize))
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != http.StatusOK || res.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("public config: HTTP %d, cache %q", res.StatusCode, res.Header.Get("Cache-Control"))
		}
		var cfg ClientConfig
		dec := json.NewDecoder(bytes.NewReader(body))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&cfg); err != nil || dec.Decode(new(any)) != io.EOF {
			t.Fatal("public config is not exactly the public schema")
		}
		if cfg.Revision != revision || cfg.UpdatedAt.IsZero() || !reflect.DeepEqual(cfg.ICE, ice) {
			t.Fatal("public config snapshot did not match the published revision and ICE values")
		}
		if bytes.Contains(body, []byte(adminPassword)) || bytes.Contains(body, []byte(turnSecret)) {
			t.Fatal("public config contains a private fixture credential")
		}
	}
	put := func(h *httptest.Server, revision uint64, ice RuntimeICEConfig, authorized bool, want int) {
		t.Helper()
		body, err := json.Marshal(ClientConfigUpdate{Revision: revision, ICE: ice})
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, h.URL+"/v1/admin/config", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		if authorized {
			req.SetBasicAuth(admin, adminPassword)
		}
		res, err := h.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("publication at revision %d: got HTTP %d, want %d", revision, res.StatusCode, want)
		}
	}

	db, h, c := start()
	prior := RuntimeICEConfig{STUN: "192.0.2.10:3478", TURN: "192.0.2.10:35478", TURNEnabled: true, CredentialTTLSeconds: 300}
	check(h, 1, prior)
	if err := db.AddUser("icefixture", accountTestPassword); err != nil {
		t.Fatal(err)
	}
	install := NewSecret()
	first := testLogin(t, c, "icefixture", install, "fixture desktop")
	next := prior
	next.STUNURLs = []string{"stun:192.0.2.20:2480", "stun:192.0.2.21:2580", "stun:192.0.2.22:2580", "stun:192.0.2.23:2581"}
	put(h, 1, next, false, http.StatusUnauthorized)
	bad := next
	bad.STUNURLs = []string{"turn:192.0.2.20:2480"}
	put(h, 1, bad, true, http.StatusBadRequest)
	check(h, 1, prior)
	put(h, 1, next, true, http.StatusOK)
	put(h, 1, prior, true, http.StatusConflict)
	check(h, 2, next)
	cfg, err := c.ClientConfig(t.Context())
	if err != nil || cfg.Revision != 2 || !reflect.DeepEqual(cfg.ICE, next) {
		t.Fatal("client did not consume the newly published STUN list")
	}
	cred, err := c.ICECredentials(t.Context(), first.Token)
	if err != nil || cred.Revision != 2 || cred.TURN != prior.TURN || cred.Credential == "" {
		t.Fatal("configuration publication disrupted the signed-in device's short-term TURN issuance")
	}

	h.Close()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	_, h, c = start()
	check(h, 2, next)
	if snapshot, err := c.Devices(t.Context(), first.Token); err != nil || snapshot.DeviceID != first.Snapshot.DeviceID {
		t.Fatalf("published ICE restart disrupted the saved login: %v", err)
	}
	second := testLogin(t, c, "icefixture", install, "fixture desktop")
	if second.Snapshot.DeviceID != first.Snapshot.DeviceID {
		t.Fatal("published ICE restart changed the installation's device ID")
	}
	// Roll back only the policy through the same API; revision never goes back.
	put(h, 2, prior, true, http.StatusOK)
	check(h, 3, prior)
}
