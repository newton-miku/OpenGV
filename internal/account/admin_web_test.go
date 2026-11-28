package account

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

const testWebUser = "panel-admin"
const testWebPass = "test-only-password-for-panel"

func newWebTestAccount(t *testing.T) *Server {
	t.Helper()
	s, err := OpenServer(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.ConfigureAdmin(testWebUser, testWebPass, []byte(strings.Repeat("t", 32))); err != nil {
		t.Fatal(err)
	}
	return s
}

// Exercise what the browser actually does after the 303: store the cookie,
// use it on both path prefixes, survive a dashboard refresh, then discard it.
func TestAdminBrowserCookieJourney(t *testing.T) {
	s := newWebTestAccount(t)
	ts := httptest.NewTLSServer(s)
	defer ts.Close()
	client := ts.Client()
	client.Jar, _ = cookiejar.New(nil)
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	request := func(method, path, body string, want int, headers map[string]string) (http.Header, string) {
		t.Helper()
		r, err := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		for k, v := range headers {
			r.Header.Set(k, v)
		}
		resp, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != want {
			t.Fatalf("%s %s: status %d (want %d), read error %v", method, path, resp.StatusCode, want, err)
		}
		return resp.Header, string(b)
	}
	get := func(path string, want int) (http.Header, string) { return request("GET", path, "", want, nil) }
	formHeaders := map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Origin": ts.URL, "Sec-Fetch-Site": "same-origin"}
	form := func(password string) string {
		return url.Values{"username": {testWebUser}, "password": {password}}.Encode()
	}
	h, body := get("/admin/", 200)
	if !strings.HasPrefix(h.Get("Content-Type"), "text/html") || !strings.Contains(body, `action="/admin/login"`) || h.Get("Cache-Control") != "no-store" {
		t.Fatal("anonymous entry is not the uncached login form")
	}
	if h, _ := get("/admin/dashboard", 303); h.Get("Location") != "/admin/" {
		t.Fatal("anonymous dashboard did not redirect to login")
	}
	get("/v1/admin/activity", 401)
	get("/v1/admin/system", 401)
	get("/v1/admin/health", 401)
	get("/v1/admin/audit", 401)
	h, _ = request("POST", "/admin/login", form("wrong"), 303, formHeaders)
	if h.Get("Location") != "/admin/?error=invalid" || h.Get("Set-Cookie") != "" {
		t.Fatal("failed login issued credentials or redirected incorrectly")
	}
	h, body = request("POST", "/admin/login", form(testWebPass), 303, formHeaders)
	cookies := (&http.Response{Header: h}).Cookies()
	if h.Get("Location") != "/admin/dashboard" || len(cookies) != 1 {
		t.Fatal("login must issue one cookie and redirect to dashboard")
	}
	c := cookies[0]
	if c.Name != adminCookieName || c.Path != "/" || c.Domain != "" || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode || c.MaxAge != 3600 || c.Expires.IsZero() || len(c.Value) != 64 || strings.Contains(body, c.Value) {
		t.Fatal("incorrect session cookie or token in the response body")
	}
	if h, _ := get("/admin/", 303); h.Get("Location") != "/admin/dashboard" {
		t.Fatal("logged-in entry redirected back to login")
	}
	for i := 0; i < 2; i++ {
		_, page := get("/admin/dashboard", 200)
		if !strings.Contains(page, `action="/admin/logout"`) || strings.Contains(page, `action="/admin/login"`) {
			t.Fatal("dashboard refresh returned the wrong page")
		}
	}
	get("/admin/admin.css", 200)
	get("/admin/admin.js", 200)
	get("/v1/admin/config", 200)
	systemHeaders, systemJSON := get("/v1/admin/system", 200)
	var sys struct {
		SampledAt time.Time       `json:"sampledAt"`
		CPUs      int             `json:"cpus"`
		Host      json.RawMessage `json:"host"`
	}
	if systemHeaders.Get("Cache-Control") != "no-store" || !strings.HasPrefix(systemHeaders.Get("Content-Type"), "application/json") || json.Unmarshal([]byte(systemJSON), &sys) != nil || sys.SampledAt.IsZero() || sys.CPUs < 1 || len(sys.Host) == 0 {
		t.Fatal("invalid or cacheable administrator system snapshot")
	}
	for _, path := range []string{"/v1/admin/health", "/v1/admin/audit"} {
		h, body := get(path, 200)
		if h.Get("Cache-Control") != "no-store" || !strings.HasPrefix(h.Get("Content-Type"), "application/json") || !json.Valid([]byte(body)) {
			t.Fatalf("unexpected admin read response for %s", path)
		}
	}
	_, activity := get("/v1/admin/activity", 200)
	var snap adminActivitySnapshot
	if err := json.Unmarshal([]byte(activity), &snap); err != nil || snap.Devices == nil || snap.Sessions == nil {
		t.Fatal("invalid activity contract")
	}
	request("GET", "/v1/admin/config", "", 401, map[string]string{"Authorization": "Bearer " + c.Value})
	h, _ = request("POST", "/admin/logout", "", 303, formHeaders)
	expired := (&http.Response{Header: h}).Cookies()
	if len(expired) != 1 || expired[0].MaxAge >= 0 || h.Get("Location") != "/admin/" {
		t.Fatal("logout did not clear the cookie and redirect")
	}
	get("/admin/dashboard", 303)
	get("/v1/admin/config", 401)
	request("GET", "/v1/admin/activity", "", 401, map[string]string{"Cookie": c.Name + "=" + c.Value})
	for _, path := range []string{"/v1/admin/system", "/v1/admin/health", "/v1/admin/audit"} {
		request("GET", path, "", 401, map[string]string{"Cookie": c.Name + "=" + c.Value})
	}
}

func TestAdminBrowserSessionIsolationAndExpiry(t *testing.T) {
	s := newWebTestAccount(t)
	now := time.Now()
	s.now = func() time.Time { return now }
	r := httptest.NewRequest("POST", "https://panel.test/admin/login", nil)
	api, apiStatus := s.startAdminSession(r, testWebUser, testWebPass, false)
	web, webStatus := s.startAdminSession(r, testWebUser, testWebPass, true)
	if apiStatus != 200 || webStatus != 200 {
		t.Fatal("session fixture failed")
	}
	r.AddCookie(&http.Cookie{Name: adminCookieName, Value: api.Token})
	if s.adminBrowserSession(r) {
		t.Fatal("API token accepted as browser cookie")
	}
	r.Header.Del("Cookie")
	r.AddCookie(&http.Cookie{Name: adminCookieName, Value: web.Token})
	if !s.adminBrowserSession(r) {
		t.Fatal("issued browser session not accepted")
	}
	now = web.ExpiresAt
	if s.adminBrowserSession(r) {
		t.Fatal("browser cookie still accepted at expiration")
	}
}

func TestAdminBrowserRejectsCrossSiteWrites(t *testing.T) {
	s := newWebTestAccount(t)
	for _, op := range []struct{ method, path string }{{"POST", "/admin/login"}, {"POST", "/admin/logout"}, {"PUT", "/v1/admin/config"}} {
		r := httptest.NewRequest(op.method, "https://panel.test"+op.path, nil)
		r.Header.Set("Sec-Fetch-Site", "cross-site")
		r.Header.Set("Origin", "https://other.test")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden || w.Header().Get("Set-Cookie") != "" {
			t.Fatalf("%s %s: want 403 with no cookie, got %d", op.method, op.path, w.Code)
		}
	}
}
