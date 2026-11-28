package account

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const directoryURL = "https://panel.test/v1/admin/accounts"

func directoryAdminToken(t *testing.T, s *Server, web bool) string {
	t.Helper()
	r := httptest.NewRequest("POST", "https://panel.test/v1/admin/login", nil)
	login, status := s.startAdminSession(r, testWebUser, testWebPass, web)
	if status != http.StatusOK {
		t.Fatalf("administrator login: status %d", status)
	}
	return login.Token
}

func directoryRequest(method, token, body string) *http.Request {
	r := httptest.NewRequest(method, directoryURL, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json; charset=utf-8")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	return r
}

func directoryResponse(s *Server, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

func createDirectoryAccount(s *Server, token, username, password string) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]string{"username": username, "password": password})
	return directoryResponse(s, directoryRequest("POST", token, string(body)))
}

// Compare the complete wire object: no extra keys (including secrets), no
// null arrays, and no dependence on formatting or object-key order.
func checkDirectoryAccounts(t *testing.T, s *Server, token, wantJSON string) {
	t.Helper()
	w := directoryResponse(s, directoryRequest("GET", token, ""))
	var got, want any
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &got) != nil {
		t.Fatalf("directory response: status %d, expected uncached JSON", w.Code)
	}
	if json.Unmarshal([]byte(wantJSON), &want) != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("directory did not match expected fields and rows: %s", wantJSON)
	}
}

func TestAdminAccountsAuthorizationAndCrossOrigin(t *testing.T) {
	s := newWebTestAccount(t)
	admin := directoryAdminToken(t, s, false)
	cookie := &http.Cookie{Name: adminCookieName, Value: directoryAdminToken(t, s, true)}
	checkDirectoryAccounts(t, s, admin, `{"accounts":[]}`)
	if err := s.AddUser("regular", accountTestPassword); err != nil {
		t.Fatal(err)
	}
	device := testLogin(t, newTestClient(t, s), "regular", NewSecret(), "A")
	for _, token := range []string{"", device.Token} {
		for _, method := range []string{"GET", "POST"} {
			r := directoryRequest(method, token, "invalid")
			r.Header.Set("Content-Type", "text/plain") // Authentication must precede body checks.
			if w := directoryResponse(s, r); w.Code != http.StatusUnauthorized || w.Body.Len() != 0 {
				t.Fatalf("non-admin %s: status %d, body length %d", method, w.Code, w.Body.Len())
			}
		}
	}
	anonymous := directoryRequest("POST", "", "invalid")
	anonymous.Header.Set("Sec-Fetch-Site", "cross-site")
	if w := directoryResponse(s, anonymous); w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous cross-site create: status %d, expected auth check first", w.Code)
	}
	const body = `{"username":"browser","password":"test-only-browser-password"}`
	for header, value := range map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://other.test"} {
		r := directoryRequest("POST", "", body)
		r.AddCookie(cookie)
		r.Header.Set(header, value)
		if w := directoryResponse(s, r); w.Code != http.StatusForbidden {
			t.Fatalf("cross-site create (%s): status %d", header, w.Code)
		}
	}
	// The same cookie succeeds from the dashboard's origin; cross-site calls
	// above must not have created the row.
	r := directoryRequest("POST", "", body)
	r.Header.Set("Origin", "https://panel.test")
	r.AddCookie(cookie)
	if w := directoryResponse(s, r); w.Code != http.StatusCreated || w.Body.Len() != 0 {
		t.Fatalf("same-origin create: status %d, body length %d", w.Code, w.Body.Len())
	}
}

func TestAdminAccountsSignedInCounts(t *testing.T) {
	s := newWebTestAccount(t)
	now := time.Unix(1700000000, 0)
	s.now = func() time.Time { return now }
	admin := directoryAdminToken(t, s, false)
	c := newTestClient(t, s)
	if err := s.EnableGuestDesktop(); err != nil {
		t.Fatal(err)
	}
	key, err := NewViewKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.OpenGuestDesktopReceiver(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	checkDirectoryAccounts(t, s, admin, `{"accounts":[]}`) // The guest and admin are not accounts.
	for _, name := range []string{"zeta", " Alpha "} {
		if w := createDirectoryAccount(s, admin, name, accountTestPassword); w.Code != http.StatusCreated || w.Body.Len() != 0 {
			t.Fatalf("create %q: status %d, body length %d", name, w.Code, w.Body.Len())
		}
	}
	check := func(enrolled, signedIn int) {
		t.Helper()
		checkDirectoryAccounts(t, s, admin, fmt.Sprintf(`{"accounts":[{"username":"alpha","enrolledDevices":%d,"signedInDevices":%d},{"username":"zeta","enrolledDevices":0,"signedInDevices":0}]}`, enrolled, signedIn))
	}
	check(0, 0)
	installation := NewSecret()
	testLogin(t, c, "alpha", installation, "A")
	a := testLogin(t, c, "alpha", installation, "A") // Token rotation is still one installation.
	b := testLogin(t, c, "alpha", NewSecret(), "B")
	if len(b.Snapshot.Devices) != 2 {
		t.Fatal("account snapshot did not see both installations")
	}
	s.mu.Lock()
	now = now.Add(onlineFor + time.Second)
	s.mu.Unlock()
	check(2, 2) // Both heartbeats are stale, but both account sessions are live.
	if err := c.Logout(t.Context(), b.Token); err != nil {
		t.Fatal(err)
	}
	check(2, 1)
	s.mu.Lock()
	now = a.ExpiresAt
	s.mu.Unlock()
	admin = directoryAdminToken(t, s, false) // Fresh admin, exactly expired device.
	check(2, 0)
}

func TestAdminAccountsDuplicatePreservesPasswordAndSession(t *testing.T) {
	s := newWebTestAccount(t)
	admin := directoryAdminToken(t, s, false)
	if w := createDirectoryAccount(s, admin, "existing", accountTestPassword); w.Code != http.StatusCreated {
		t.Fatalf("initial create: status %d", w.Code)
	}
	c := newTestClient(t, s)
	login := testLogin(t, c, "existing", NewSecret(), "A")
	before, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	const replacement = "different-test-only-password"
	w := createDirectoryAccount(s, admin, " EXISTING ", replacement)
	if w.Code != http.StatusConflict || w.Body.Len() != 0 {
		t.Fatalf("duplicate: status %d, body length %d", w.Code, w.Body.Len())
	}
	after, err := os.ReadFile(s.path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("duplicate changed the persisted directory")
	}
	if _, err := c.Devices(t.Context(), login.Token); err != nil {
		t.Fatalf("duplicate revoked the active session: %v", err)
	}
	if _, err := c.Login(t.Context(), LoginRequest{"existing", replacement, NewSecret(), "B"}); !errors.Is(err, ErrCredentials) {
		t.Fatalf("duplicate password login: got %v, want credential failure", err)
	}
	testLogin(t, c, "existing", NewSecret(), "B") // Original password still works.
}

func TestAdminAccountsValidationAndBodyLimit(t *testing.T) {
	s := newWebTestAccount(t)
	admin := directoryAdminToken(t, s, false)
	const valid = `{"username":"new-user","password":"test-only-account-password"}`
	for _, tc := range []struct {
		name, media, body string
		unknownLength     bool
		want              int
	}{
		{"media type", "text/plain", valid, false, http.StatusUnsupportedMediaType},
		{"missing type", "", valid, false, http.StatusUnsupportedMediaType},
		{"malformed", "application/json", "{", false, http.StatusBadRequest},
		{"trailing value", "application/json", valid + "{}", false, http.StatusBadRequest},
		{"missing password", "application/json", `{"username":"new-user"}`, false, http.StatusBadRequest},
		{"invalid name", "application/json", strings.Replace(valid, "new-user", "x/y", 1), false, http.StatusBadRequest},
		{"short password", "application/json", strings.Replace(valid, "test-only-account-password", "short", 1), false, http.StatusBadRequest},
		{"long password", "application/json", strings.Replace(valid, "test-only-account-password", strings.Repeat("x", 129), 1), false, http.StatusBadRequest},
		{"invalid UTF-8", "application/json", strings.Replace(valid, "test-only", "test-\xffonly", 1), false, http.StatusBadRequest},
		{"declared size", "application/json", valid + strings.Repeat(" ", maxRequest), false, http.StatusRequestEntityTooLarge},
		{"actual size", "application/json", valid + strings.Repeat(" ", maxRequest), true, http.StatusRequestEntityTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := directoryRequest("POST", admin, tc.body)
			r.Header.Set("Content-Type", tc.media)
			if tc.unknownLength {
				r.ContentLength = -1
			}
			if w := directoryResponse(s, r); w.Code != tc.want || w.Body.Len() != 0 {
				t.Fatalf("status %d, want %d (empty body), got body length %d", w.Code, tc.want, w.Body.Len())
			}
		})
	}
	checkDirectoryAccounts(t, s, admin, `{"accounts":[]}`)
}

func TestAdminAccountsConcurrentCreatePersistsWinner(t *testing.T) {
	s := newWebTestAccount(t)
	admin := directoryAdminToken(t, s, false)
	type result struct {
		password string
		response *httptest.ResponseRecorder
	}
	results := make(chan result, 2)
	start := make(chan struct{})
	for _, p := range []string{"first-test-only-password", "second-test-only-password"} {
		go func() {
			<-start
			results <- result{p, createDirectoryAccount(s, admin, "raced", p)}
		}()
	}
	close(start)
	a, b := <-results, <-results
	if a.response.Code != http.StatusCreated {
		a, b = b, a
	}
	if a.response.Code != http.StatusCreated || b.response.Code != http.StatusConflict || a.response.Body.Len()+b.response.Body.Len() != 0 {
		t.Fatalf("concurrent creates: status %d and %d, expected one empty 201 and one empty 409", a.response.Code, b.response.Code)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenServer(filepath.Dir(s.path))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	c := newTestClient(t, reopened)
	for _, tc := range []struct {
		pass string
		want error
	}{{a.password, nil}, {b.password, ErrCredentials}} {
		if _, err := c.Login(t.Context(), LoginRequest{"raced", tc.pass, NewSecret(), "A"}); !errors.Is(err, tc.want) {
			t.Fatalf("reopened account login: got %v, want %v", err, tc.want)
		}
	}
}

func TestAdminAccountsCapacityDistinctFromDuplicate(t *testing.T) {
	s := newWebTestAccount(t)
	admin := directoryAdminToken(t, s, false)
	// Seed a full directory without performing hundreds of password hashes.
	fixture := newStoredUser(accountTestPassword)
	for i := range maxAccounts {
		s.data.Users[fmt.Sprintf("full-%d", i)] = fixture
	}
	for _, tc := range []struct {
		name string
		want int
	}{{"new-user", http.StatusUnprocessableEntity}, {"full-0", http.StatusConflict}} {
		if w := createDirectoryAccount(s, admin, tc.name, accountTestPassword); w.Code != tc.want || w.Body.Len() != 0 {
			t.Fatalf("create at capacity: status %d, want %d (empty body)", w.Code, tc.want)
		}
	}
	if len(s.data.Users) != maxAccounts {
		t.Fatal("directory size changed at capacity")
	}
}

func TestAdminAccountsFailedSaveLeavesDirectoryUnchanged(t *testing.T) {
	s := newWebTestAccount(t)
	admin := directoryAdminToken(t, s, false)
	s.path = filepath.Join(t.TempDir(), "missing", "directory.json")
	if w := createDirectoryAccount(s, admin, "not-saved", accountTestPassword); w.Code != http.StatusInternalServerError || w.Body.Len() != 0 {
		t.Fatalf("failed save: status %d, body length %d", w.Code, w.Body.Len())
	}
	checkDirectoryAccounts(t, s, admin, `{"accounts":[]}`)
}
