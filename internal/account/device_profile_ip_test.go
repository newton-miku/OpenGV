package account

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestProfilePeerIP(t *testing.T) {
	const local = "127.0.0.1:40000"
	one := func(v string) []string { return []string{v} }
	for _, tc := range []struct {
		name, peer string
		trusted    bool
		real       []string
		want       string
	}{
		{"direct v4", "192.0.2.7:40001", false, one("198.51.100.9"), "192.0.2.7"},
		{"direct v6", "[2001:0db8:0:0:0:0:0:1]:40002", false, nil, "2001:db8::1"},
		{"direct mapped", "[::ffff:192.0.2.7]:40003", false, nil, "192.0.2.7"},
		{"off even on loopback", local, false, one("198.51.100.9"), "127.0.0.1"},
		{"non-loopback ignores headers", "[2001:db8::5]:40004", true, one("198.51.100.9"), "2001:db8::5"},
		{"loopback v4", "127.7.8.9:40005", true, one("198.51.100.9"), "198.51.100.9"},
		{"loopback v6", "[::1]:40006", true, one("2001:0db8:0:0:0:0:0:c"), "2001:db8::c"},
		{"mapped loopback and client", "[::ffff:127.0.0.1]:40007", true, one("::ffff:198.51.100.9"), "198.51.100.9"},
		{"no fallback to proxy or XFF", local, true, nil, ""},
		{"empty header", local, true, one(""), ""},
		{"comma chain", local, true, one("198.51.100.9, 192.0.2.7"), ""},
		{"repeated values", local, true, []string{"198.51.100.9", "198.51.100.9"}, ""},
		{"zone", local, true, one("fe80::1%test0"), ""},
		{"mapped zone", local, true, one("::ffff:198.51.100.9%test0"), ""},
		{"host instead of IP", local, true, one("client.invalid"), ""},
		{"port in real IP", local, true, one("192.0.2.7:80"), ""},
		{"brackets in real IP", local, true, one("[2001:db8::9]"), ""},
		{"whitespace in parsed header", local, true, one(" 192.0.2.7"), ""},
		{"ambiguous IPv4", local, true, one("192.000.2.7"), ""},
		{"unspecified", local, true, one("::ffff:0.0.0.0"), ""},
		{"multicast", local, true, one("ff02::1"), ""},
		{"broadcast", local, true, one("255.255.255.255"), ""},
		{"peer is not a literal", "localhost:40008", true, one("198.51.100.9"), ""},
		{"peer lacks TCP port", "127.0.0.1", true, one("198.51.100.9"), ""},
		{"peer has bad port", "127.0.0.1:99999", true, one("198.51.100.9"), ""},
		{"peer has zone", "[::1%test0]:40009", true, one("198.51.100.9"), ""},
		{"mapped peer has zone", "[::ffff:127.0.0.1%test0]:40009", true, one("198.51.100.9"), ""},
		{"missing peer", "", true, one("198.51.100.9"), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var s Server
			if tc.trusted {
				s.TrustProfileLoopbackProxy(true)
			}
			r := httptest.NewRequest(http.MethodPut, "/", nil)
			r.RemoteAddr = tc.peer
			r.Header.Set("X-Forwarded-For", "203.0.113.4, 127.0.0.1")
			for _, v := range tc.real {
				r.Header.Add("X-Real-IP", v)
			}
			if got := s.profilePeerIP(r); got != tc.want {
				t.Fatalf("profile IP = %q, want %q", got, tc.want)
			}
		})
	}
	t.Run("case variants in a header map and disabling trust", func(t *testing.T) {
		var s Server
		s.TrustProfileLoopbackProxy(true)
		r := httptest.NewRequest(http.MethodPut, "/", nil)
		r.RemoteAddr = local
		r.Header.Set("X-Real-IP", "198.51.100.9")
		r.Header["x-real-ip"] = []string{"203.0.113.4"}
		if s.profilePeerIP(r) != "" {
			t.Fatal("accepted duplicate case-variant headers")
		}
		s.TrustProfileLoopbackProxy(false)
		if got := s.profilePeerIP(r); got != "127.0.0.1" {
			t.Fatalf("disabled trust: got %q", got)
		}
	})
}

func newProfilePeerGuestServer(t *testing.T) *Server {
	t.Helper()
	s, err := OpenServer(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.EnableGuestDesktop(); err != nil {
		t.Fatal(err)
	}
	s.TrustProfileLoopbackProxy(true)
	return s
}

func profilePeerGuestRequest(t *testing.T, s *Server, method, token, ip, body string, want int) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, guestReceiverPath, strings.NewReader(body))
	r.RemoteAddr = "127.0.0.1:40123"
	r.Header.Set("X-Forwarded-For", "203.0.113.97")
	if ip != "" {
		r.Header.Set("X-Real-IP", ip)
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("guest %s status = %d, want %d", method, w.Code, want)
	}
	return w
}

func registerProfilePeerGuest(t *testing.T, s *Server, public string) GuestDesktopReceiver {
	t.Helper()
	body, err := json.Marshal(guestReceiverRequest{IDKey: public})
	if err != nil {
		t.Fatal(err)
	}
	w := profilePeerGuestRequest(t, s, http.MethodPost, "", "192.0.2.19", string(body), http.StatusOK)
	var lease GuestDesktopReceiver
	if err := json.Unmarshal(w.Body.Bytes(), &lease); err != nil || !validDeviceID(lease.DeviceID) || !ValidSecret(lease.Token) {
		t.Fatal("registration did not return a valid fixture lease")
	}
	return lease
}

func checkProfilePeerGuestIP(t *testing.T, store *GuestDeviceBinding, id, want string) {
	t.Helper()
	v, found := store.inventoryForID(id)
	if !found || v.LastActiveIP != want {
		t.Fatalf("guest profile present=%t, IP=%q; want %q", found, v.LastActiveIP, want)
	}
}

func TestGuestProfilePeerRenew(t *testing.T) {
	s := newProfilePeerGuestServer(t)
	g := registerProfilePeerGuest(t, s, newTestViewKey(t).Public())
	store := s.guestDeviceBindings
	checkProfilePeerGuestIP(t, store, g.DeviceID, "") // registration is not a heartbeat
	profilePeerGuestRequest(t, s, http.MethodGet, g.Token, "192.0.2.20", "", http.StatusMethodNotAllowed)
	profilePeerGuestRequest(t, s, http.MethodPut, NewSecret(), "192.0.2.20", "", http.StatusUnauthorized)
	checkProfilePeerGuestIP(t, store, g.DeviceID, "")
	const ip = "198.51.100.21"
	profilePeerGuestRequest(t, s, http.MethodPut, g.Token, ip, "", http.StatusNoContent)
	checkProfilePeerGuestIP(t, store, g.DeviceID, ip)

	// Backdate the file: an unnecessary save now has a distinguishable mtime
	// even on filesystems with coarse timestamp precision.
	stamp := time.Unix(1600000000, 0)
	if err := os.Chtimes(store.path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	for _, unchanged := range []string{ip, "", "203.0.113.12, 192.0.2.12"} {
		profilePeerGuestRequest(t, s, http.MethodPut, g.Token, unchanged, "", http.StatusNoContent)
	}
	profilePeerGuestRequest(t, s, http.MethodDelete, g.Token, "192.0.2.20", "", http.StatusNoContent)
	profilePeerGuestRequest(t, s, http.MethodPut, g.Token, "192.0.2.20", "", http.StatusUnauthorized)
	st, err := os.Stat(store.path)
	if err != nil {
		t.Fatal(err)
	}
	if !st.ModTime().Equal(stamp) {
		t.Fatal("unchanged/unknown IP or revoked lease rewrote guest bindings")
	}
	checkProfilePeerGuestIP(t, store, g.DeviceID, ip)
}

func TestGuestProfilePeerSupersededLease(t *testing.T) {
	s := newProfilePeerGuestServer(t)
	pub := newTestViewKey(t).Public()
	old, current := registerProfilePeerGuest(t, s, pub), registerProfilePeerGuest(t, s, pub)
	if old.DeviceID != current.DeviceID || old.Token == current.Token {
		t.Fatal("expected different leases for the same fixture ID")
	}
	profilePeerGuestRequest(t, s, http.MethodPut, current.Token, "2001:db8::7", "", http.StatusNoContent)
	profilePeerGuestRequest(t, s, http.MethodPut, old.Token, "192.0.2.20", "", http.StatusNoContent)
	checkProfilePeerGuestIP(t, s.guestDeviceBindings, current.DeviceID, "2001:db8::7")
	profilePeerGuestRequest(t, s, http.MethodDelete, old.Token, "192.0.2.20", "", http.StatusNoContent)
	profilePeerGuestRequest(t, s, http.MethodPut, current.Token, "203.0.113.26", "", http.StatusNoContent)
	checkProfilePeerGuestIP(t, s.guestDeviceBindings, current.DeviceID, "203.0.113.26")
}

func TestGuestProfilePeerDiskFailureRetries(t *testing.T) {
	s := newProfilePeerGuestServer(t)
	now := time.Unix(1700000000, 0)
	s.now = func() time.Time { return now }
	g := registerProfilePeerGuest(t, s, newTestViewKey(t).Public())
	store := s.guestDeviceBindings
	const previous, next = "192.0.2.24", "203.0.113.25"
	profilePeerGuestRequest(t, s, http.MethodPut, g.Token, previous, "", http.StatusNoContent)
	checkProfilePeerGuestIP(t, store, g.DeviceID, previous)

	path := store.path // regular fixture file; using it as a parent fails on every OS
	store.path = filepath.Join(path, "not-a-directory")
	now = now.Add(viewReceiverTTL - time.Second)
	profilePeerGuestRequest(t, s, http.MethodPut, g.Token, next, "", http.StatusNoContent)
	checkProfilePeerGuestIP(t, store, g.DeviceID, previous)
	store.path = path
	now = now.Add(2 * time.Second) // would be expired if the previous PUT had not extended the lease
	profilePeerGuestRequest(t, s, http.MethodPut, g.Token, next, "", http.StatusNoContent)
	checkProfilePeerGuestIP(t, store, g.DeviceID, next)
	restored, err := loadGuestDeviceBindings(path)
	if err != nil {
		t.Fatal(err)
	}
	checkProfilePeerGuestIP(t, restored, g.DeviceID, next)
	now = now.Add(viewReceiverTTL)
	profilePeerGuestRequest(t, s, http.MethodPut, g.Token, previous, "", http.StatusUnauthorized)
	checkProfilePeerGuestIP(t, store, g.DeviceID, next)
}
