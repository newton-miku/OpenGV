package account

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const accountTestPassword = "test-only-passphrase-A9"

func newTestClient(t *testing.T, db *Server) *Client {
	t.Helper()
	srv := httptest.NewTLSServer(db)
	t.Cleanup(srv.Close)
	c, err := NewClient(srv.URL, false)
	if err != nil {
		t.Fatal(err)
	}
	c.http.Transport = srv.Client().Transport // trust only the test server's certificate
	return c
}

func testLogin(t *testing.T, c *Client, username, installation, name string) LoginResult {
	t.Helper()
	r, err := c.Login(t.Context(), LoginRequest{username, accountTestPassword, installation, name})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestAccountDirectoryIsolationAndRevocation(t *testing.T) {
	dir := t.TempDir()
	db, err := OpenServer(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if other, err := OpenServer(dir); err == nil {
		other.Close()
		t.Fatal("two servers opened the same database")
	}
	for _, u := range []string{"alice", "bob"} {
		if err := db.AddUser(u, accountTestPassword); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.AddUser(" Alice ", accountTestPassword); !errors.Is(err, ErrUserExists) {
		t.Fatalf("duplicate username: %v", err)
	}
	c := newTestClient(t, db)
	aInstall, bInstall := NewSecret(), NewSecret()
	for _, req := range []LoginRequest{
		{"alice", "incorrect passphrase", aInstall, "This PC"},
		{"missing", accountTestPassword, aInstall, "This PC"},
	} {
		if _, err := c.Login(t.Context(), req); !errors.Is(err, ErrCredentials) {
			t.Fatalf("credential result = %v", err)
		}
	}
	a := testLogin(t, c, " Alice ", aInstall, "本机")
	b := testLogin(t, c, "alice", bInstall, "笔记本")
	other := testLogin(t, c, "bob", aInstall, "Other account")
	if len(a.Snapshot.Devices) != 1 || len(b.Snapshot.Devices) != 2 || len(other.Snapshot.Devices) != 1 || other.Snapshot.DeviceID == a.Snapshot.DeviceID {
		t.Fatalf("directory isolation failed: a=%+v b=%+v other=%+v", a.Snapshot, b.Snapshot, other.Snapshot)
	}
	if err := c.RemoveDevice(t.Context(), other.Token, a.Snapshot.DeviceID); !errors.Is(err, ErrDevice) {
		t.Fatalf("cross-account removal result = %v", err)
	}
	if err := c.RemoveDevice(t.Context(), a.Token, a.Snapshot.DeviceID); !errors.Is(err, ErrDevice) {
		t.Fatalf("self-removal result = %v", err)
	}
	rotated := testLogin(t, c, "alice", aInstall, "本机（更新）")
	if a.Token == rotated.Token || a.Snapshot.DeviceID != rotated.Snapshot.DeviceID {
		t.Fatal("relogin did not rotate token while preserving the device ID")
	}
	if _, err := c.Devices(t.Context(), a.Token); !errors.Is(err, ErrSession) {
		t.Fatalf("superseded token result = %v", err)
	}
	if err := c.RemoveDevice(t.Context(), rotated.Token, b.Snapshot.DeviceID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Devices(t.Context(), b.Token); !errors.Is(err, ErrSession) {
		t.Fatalf("removed device token result = %v", err)
	}
	got, err := c.Devices(t.Context(), rotated.Token)
	if err != nil || len(got.Devices) != 1 || got.Devices[0].Name != "本机（更新）" || !got.Devices[0].Online {
		t.Fatalf("directory after removal = %+v, %v", got, err)
	}
	if err := c.Logout(t.Context(), other.Token); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Devices(t.Context(), other.Token); !errors.Is(err, ErrSession) {
		t.Fatalf("logout did not invalidate token: %v", err)
	}
	persisted, err := os.ReadFile(filepath.Join(dir, "directory.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{accountTestPassword, aInstall, bInstall, rotated.Token} {
		if bytes.Contains(persisted, []byte(secret)) {
			t.Fatal("plaintext credential appeared in the directory")
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenServer(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	c = newTestClient(t, reopened)
	resumed, err := c.Devices(t.Context(), rotated.Token)
	if err != nil || resumed.DeviceID != rotated.Snapshot.DeviceID || resumed.Username != "alice" {
		t.Fatalf("restart lost the authenticated installation: %+v, %v", resumed, err)
	}
	if _, err := c.Devices(t.Context(), other.Token); !errors.Is(err, ErrSession) {
		t.Fatalf("logout was undone by restart: %v", err)
	}
	if _, err := c.Devices(t.Context(), b.Token); !errors.Is(err, ErrSession) {
		t.Fatalf("removed device returned after restart: %v", err)
	}
	relogin := testLogin(t, c, "alice", aInstall, "本机（更新）")
	if relogin.Snapshot.DeviceID != rotated.Snapshot.DeviceID || len(relogin.Snapshot.Devices) != 1 {
		t.Fatalf("restart lost enrollment state: %+v", relogin.Snapshot)
	}
}

func TestAccountLogoutAndRemoteRemovalUpdatePeerDirectory(t *testing.T) {
	db, err := OpenServer(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.AddUser("alice", accountTestPassword); err != nil {
		t.Fatal(err)
	}
	c := newTestClient(t, db)
	aInstall, bInstall := NewSecret(), NewSecret()
	a := testLogin(t, c, "alice", aInstall, "Desktop")
	b := testLogin(t, c, "alice", bInstall, "Laptop")
	if err := c.Logout(t.Context(), b.Token); err != nil {
		t.Fatal(err)
	}
	got, err := c.Devices(t.Context(), a.Token)
	if err != nil || len(got.Devices) != 1 || got.Devices[0].ID != a.Snapshot.DeviceID {
		t.Fatalf("signed-out device remained in peer directory: %+v, %v", got, err)
	}
	if _, err := c.Devices(t.Context(), b.Token); !errors.Is(err, ErrSession) {
		t.Fatalf("signed-out token remained valid: %v", err)
	}

	// Hiding a signed-out enrollment must not throw away its stable identity.
	relogged := testLogin(t, c, "alice", bInstall, "Laptop")
	if relogged.Snapshot.DeviceID != b.Snapshot.DeviceID {
		t.Fatalf("device ID changed after logout: before=%q after=%q", b.Snapshot.DeviceID, relogged.Snapshot.DeviceID)
	}
	if err := c.RemoveDevice(t.Context(), a.Token, relogged.Snapshot.DeviceID); err != nil {
		t.Fatal(err)
	}
	got, err = c.Devices(t.Context(), a.Token)
	if err != nil || len(got.Devices) != 1 || got.Devices[0].ID != a.Snapshot.DeviceID {
		t.Fatalf("remotely revoked device remained in peer directory: %+v, %v", got, err)
	}
	if _, err := c.Devices(t.Context(), relogged.Token); !errors.Is(err, ErrSession) {
		t.Fatalf("remotely revoked token remained valid: %v", err)
	}
	afterRemote := testLogin(t, c, "alice", bInstall, "Laptop")
	if afterRemote.Snapshot.DeviceID != b.Snapshot.DeviceID {
		t.Fatalf("device ID changed after remote sign-out: before=%q after=%q", b.Snapshot.DeviceID, afterRemote.Snapshot.DeviceID)
	}
	got, err = c.Devices(t.Context(), a.Token)
	if err != nil || len(got.Devices) != 2 {
		t.Fatalf("explicit re-login did not restore the device: %+v, %v", got, err)
	}
}

func TestAccountPresenceExpiryAndLoginThrottle(t *testing.T) {
	db, err := OpenServer(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.AddUser("alice", accountTestPassword); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	db.now = func() time.Time { return now }
	advance := func(d time.Duration) {
		db.mu.Lock()
		now = now.Add(d)
		db.mu.Unlock()
	}
	c := newTestClient(t, db)
	a := testLogin(t, c, "alice", NewSecret(), "A")
	b := testLogin(t, c, "alice", NewSecret(), "B")
	advance(onlineFor + time.Second)
	out, err := c.Devices(t.Context(), a.Token)
	if err != nil || len(out.Devices) != 2 {
		t.Fatalf("presence refresh = %+v, %v", out, err)
	}
	for _, d := range out.Devices {
		if d.Online != (d.ID == a.Snapshot.DeviceID) {
			t.Fatalf("unexpected presence: %+v", out.Devices)
		}
	}
	advance(tokenLifetime)
	for _, token := range []string{a.Token, b.Token} {
		if _, err := c.Devices(t.Context(), token); !errors.Is(err, ErrSession) {
			t.Fatalf("expired token result = %v", err)
		}
	}
	bad := LoginRequest{"alice", "wrong passphrase", NewSecret(), "A"}
	for range 8 {
		if _, err := c.Login(t.Context(), bad); !errors.Is(err, ErrCredentials) {
			t.Fatalf("pre-throttle result = %v", err)
		}
	}
	if _, err := c.Login(t.Context(), bad); !errors.Is(err, ErrBusy) {
		t.Fatalf("throttled result = %v", err)
	}
}

func TestAccountOriginAndRedirectPolicy(t *testing.T) {
	for _, tc := range []struct {
		origin  string
		dev, ok bool
	}{
		{"https://accounts.example.test", false, true},
		{"https://accounts.example.test/", false, true},
		{"https://accounts.example.test/path", false, false},
		{"https://accounts.example.test/?", true, false},
		{"https://identity@accounts.example.test", true, false},
		{"https://accounts.example.test/#fragment", true, false},
		{"http://127.0.0.1:8433", false, false},
		{"http://127.0.0.1:8433", true, true},
		{"http://[::1]:8433", true, true},
		{"http://localhost:8433", true, false},
		{"http://192.0.2.10:8433", true, false},
	} {
		if _, err := NewClient(tc.origin, tc.dev); (err == nil) != tc.ok {
			t.Errorf("origin %q dev=%t: %v", tc.origin, tc.dev, err)
		}
	}
	arrived := make(chan struct{}, 1)
	dst := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer dst.Close()
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, dst.URL, http.StatusTemporaryRedirect)
	}))
	defer src.Close()
	c, err := NewClient(src.URL, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Logout(context.Background(), NewSecret()); !errors.Is(err, ErrService) {
		t.Fatalf("redirect result = %v", err)
	}
	select {
	case <-arrived:
		t.Fatal("credentials could have been forwarded in a redirect")
	default:
	}
}

func TestAccountRequestLimits(t *testing.T) {
	db, err := OpenServer(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, tc := range []struct {
		path, body, mime, origin string
		status                   int
	}{
		{"/v1/login", "{}", "text/plain", "", http.StatusUnsupportedMediaType},
		{"/v1/login", "{}{}", "application/json", "", http.StatusBadRequest},
		{"/v1/login", "{}", "application/json", "https://example.test", http.StatusBadRequest},
		{"/v1/login?", "{}", "application/json", "", http.StatusBadRequest},
		{"/v1/../v1/login", "{}", "application/json", "", http.StatusBadRequest},
		{"/v1/login", strings.Repeat(" ", maxRequest) + "{}", "application/json", "", http.StatusRequestEntityTooLarge},
	} {
		req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", tc.mime)
		req.Header.Set("Origin", tc.origin)
		res := httptest.NewRecorder()
		db.ServeHTTP(res, req)
		if res.Code != tc.status || res.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%q: got %d, want %d", tc.path, res.Code, tc.status)
		}
	}
}

func TestInstallationPersistsAndPreservesInvalidFile(t *testing.T) {
	dir := t.TempDir()
	id, err := LoadInstallation(dir)
	if err != nil || !ValidSecret(id) {
		t.Fatalf("create installation: %v", err)
	}
	if again, err := LoadInstallation(dir); again != id || err != nil {
		t.Fatalf("reload installation: %v", err)
	}
	path := filepath.Join(dir, "account-installation.v1")
	bad := []byte("damaged")
	if err := os.WriteFile(path, bad, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadInstallation(dir); err == nil {
		t.Fatal("invalid marker was silently replaced")
	}
	if b, err := os.ReadFile(path); err != nil || !bytes.Equal(b, bad) {
		t.Fatalf("invalid marker changed: %v", err)
	}
}
