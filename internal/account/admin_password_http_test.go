package account

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

const passwordEndpoint = "https://panel.test/v1/admin/password"
const changedAdminPassword = "  new 密码 with spaces  "

func passwordJSON(current, next string) string {
	b, err := json.Marshal(adminPasswordChange{current, next})
	if err != nil {
		panic(err)
	}
	return string(b)
}

func passwordHTTP(token, body string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, passwordEndpoint, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json; charset=utf-8")
	if token != "" {
		r.AddCookie(&http.Cookie{Name: adminCookieName, Value: token})
	}
	return r
}

func passwordResponse(t *testing.T, s *Server, r *http.Request, want int) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("%s %s: status %d, want %d", r.Method, r.URL.Path, w.Code, want)
	}
	return w
}

func passwordLogin(t *testing.T, s *Server, pass string, web bool) AdminLoginResponse {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "https://panel.test/v1/admin/login", nil)
	login, status := s.startAdminSession(r, testWebUser, pass, web)
	if status != http.StatusOK {
		t.Fatalf("admin session fixture: status %d", status)
	}
	return login
}

func passwordBasic(t *testing.T, s *Server, pass string, want int) {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, "https://panel.test/v1/admin/config", nil)
	r.RemoteAddr = "192.0.2.2:4100" // Basic client is distinct from the browser.
	r.SetBasicAuth(testWebUser, pass)
	passwordResponse(t, s, r, want)
}

func TestAdminPasswordCookiePermissionAndOrigin(t *testing.T) {
	s := newWebTestAccount(t)
	web := passwordLogin(t, s, testWebPass, true)
	api := passwordLogin(t, s, testWebPass, false)
	body := passwordJSON(testWebPass, changedAdminPassword)
	for _, tc := range []struct {
		name, cookie string
		headers      []string
		basic        bool
	}{
		{"anonymous", "", nil, false}, {"API token as cookie", api.Token, nil, false},
		{"Basic only", "", nil, true}, {"Basic plus web cookie", web.Token, nil, true},
		{"API bearer only", "", []string{"Bearer " + api.Token}, false},
		{"API bearer plus web cookie", web.Token, []string{"Bearer " + api.Token}, false},
		{"web token as bearer", "", []string{"Bearer " + web.Token}, false},
		{"empty Authorization", web.Token, []string{""}, false},
		{"multiple Authorization", web.Token, []string{"", "Bearer " + api.Token}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := passwordHTTP(tc.cookie, body)
			for _, h := range tc.headers {
				r.Header.Add("Authorization", h)
			}
			if tc.basic {
				r.SetBasicAuth(testWebUser, testWebPass)
			}
			if w := passwordResponse(t, s, r, 401); w.Header().Get("Set-Cookie") != "" {
				t.Fatal("failed request set a cookie")
			}
		})
	}
	r := passwordHTTP(web.Token, body)
	r.AddCookie(&http.Cookie{Name: adminCookieName, Value: web.Token})
	passwordResponse(t, s, r, 401)
	for _, metadata := range []bool{false, true} {
		r := passwordHTTP(web.Token, body)
		r.Header.Set("Origin", "https://other.example")
		if metadata {
			r.Header.Set("Sec-Fetch-Site", "cross-site")
		}
		passwordResponse(t, s, r, 403)
	}
	if s.adminRotated != nil {
		t.Fatal("rejected origin or credentials rotated the password")
	}
	s.now = func() time.Time { return web.ExpiresAt }
	passwordResponse(t, s, passwordHTTP(web.Token, body), 401)
}

func TestAdminPasswordInputAndBodyBounds(t *testing.T) {
	s := newWebTestAccount(t)
	cookie := passwordLogin(t, s, testWebPass, true).Token
	body := passwordJSON(testWebPass, changedAdminPassword)
	for _, media := range []string{"", "text/plain", "application/x-www-form-urlencoded", "application/json;bad"} {
		r := passwordHTTP(cookie, body)
		r.Header.Set("Content-Type", media)
		passwordResponse(t, s, r, 415)
	}
	r := passwordHTTP(cookie, body)
	r.Header.Add("Content-Type", "application/json")
	passwordResponse(t, s, r, 415)
	r = passwordHTTP(cookie, body)
	r.URL.RawQuery = "unrelated=1"
	passwordResponse(t, s, r, 400)
	for _, length := range []int64{-1, maxAdminPasswordBody + 1} {
		r := passwordHTTP(cookie, body+strings.Repeat(" ", maxAdminPasswordBody))
		r.ContentLength = length
		passwordResponse(t, s, r, 413)
	}
	for _, b := range []string{
		"", "null", "[]", "{}", body + " {}", body[:len(body)-1] + ",\"other\":1}",
		body[:len(body)-1] + ",\"newPassword\":\"duplicate member\"}", strings.Replace(body, "newPassword", "NewPassword", 1),
		strings.Replace(body, "with", string([]byte{0xff}), 1), strings.Replace(body, "with", "\\ud800", 1),
		passwordJSON("short", changedAdminPassword), passwordJSON(testWebPass, "short"),
		passwordJSON(testWebPass, strings.Repeat("界", 43)), passwordJSON("first\nsecond line", changedAdminPassword),
		passwordJSON(testWebPass, "one\r\ntwo long enough"), passwordJSON(testWebPass, "one\u2028two long enough"),
		passwordJSON(testWebPass, testWebPass),
	} {
		if w := passwordResponse(t, s, passwordHTTP(cookie, b), 400); w.Body.Len() != 0 {
			t.Fatal("validation echoed body data")
		}
	}
	r = passwordHTTP(cookie, body)
	r.ContentLength = -1
	r.Body = io.NopCloser(iotest.ErrReader(errors.New("read failed")))
	passwordResponse(t, s, r, 400)
	passwordResponse(t, s, passwordHTTP(cookie, passwordJSON("wrong-but-long", changedAdminPassword)), 403)
	if s.adminRotated != nil {
		t.Fatal("failed input changed effective credential")
	}
	// Exactly 128 encoded bytes, unchanged by trimming or normalization.
	next := strings.Repeat("界", 42) + "é"
	r = passwordHTTP(cookie, passwordJSON(testWebPass, next))
	r.ContentLength = -1
	passwordResponse(t, s, r, 204)
	passwordBasic(t, s, next, 200)
}

func TestAdminPasswordTLSRevocationAndDesktopIsolation(t *testing.T) {
	s := newWebTestAccount(t)
	if err := s.AddUser(testWebUser, accountTestPassword); err != nil {
		t.Fatal(err)
	} // independent desktop account, same username
	c := newTestClient(t, s)
	user := testLogin(t, c, testWebUser, NewSecret(), "desktop fixture")
	urlTS := httptest.NewTLSServer(s)
	defer urlTS.Close()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	browser := &http.Client{Transport: urlTS.Client().Transport, Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	u, err := url.Parse(urlTS.URL)
	if err != nil {
		t.Fatal(err)
	}
	request := func(method, path, media, body string, want int) http.Header {
		t.Helper()
		r, err := http.NewRequestWithContext(t.Context(), method, urlTS.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Origin", urlTS.URL)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		if media != "" {
			r.Header.Set("Content-Type", media)
		}
		resp, err := browser.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != want {
			t.Fatalf("%s %s: status %d, want %d, read error %v", method, path, resp.StatusCode, want, err)
		}
		if want == 204 && len(b) != 0 {
			t.Fatal("204 carried unexpected body")
		}
		return resp.Header
	}
	form := func(pass string) string { return url.Values{"username": {testWebUser}, "password": {pass}}.Encode() }
	login := request("POST", "/admin/login", "application/x-www-form-urlencoded", form(testWebPass), 303)
	if login.Get("Location") != "/admin/dashboard" || len(jar.Cookies(u)) != 1 {
		t.Fatal("TLS browser login failed")
	}
	web1 := jar.Cookies(u)[0].Value
	web2 := passwordLogin(t, s, testWebPass, true).Token
	api := passwordLogin(t, s, testWebPass, false).Token
	request("PUT", "/v1/admin/config", "application/json", "{\"stun\":\"192.0.2.1:3478\",\"turn\":\"192.0.2.2:3478\",\"turnEnabled\":true}", 200)
	cfgBefore, err := c.ClientConfig(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	read := func(path string) []byte {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	// Take the isolation baseline after an enrolled device has a profile
	// and its first real heartbeat. Either operation is an intentional write;
	// administrator rotation and later same-address polls must change neither.
	if err := c.ReportDeviceProfile(t.Context(), user.Token, DeviceProfile{OS: "fixture", MemoryMiB: 2048}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Devices(t.Context(), user.Token); err != nil {
		t.Fatal(err)
	}
	accountsBefore, cfgFileBefore := read(s.path), read(s.runtime.path)
	passwordResponse(t, s, passwordHTTP(user.Token, passwordJSON(testWebPass, changedAdminPassword)), 401)
	h := request("POST", "/v1/admin/password", "application/json", passwordJSON(testWebPass, changedAdminPassword), 204)
	expired := (&http.Response{Header: h}).Cookies()
	if h.Get("Cache-Control") != "no-store" || len(expired) != 1 || expired[0].Name != adminCookieName || expired[0].Path != "/" || expired[0].Domain != "" || expired[0].Value != "" || expired[0].MaxAge >= 0 || !expired[0].Secure || !expired[0].HttpOnly || expired[0].SameSite != http.SameSiteStrictMode || len(jar.Cookies(u)) != 0 {
		t.Fatal("TLS response did not delete the secure host cookie")
	}
	request("GET", "/v1/admin/config", "", "", 401)
	for _, web := range []string{web1, web2} {
		r := httptest.NewRequest("GET", "https://panel.test/v1/admin/config", nil)
		r.AddCookie(&http.Cookie{Name: adminCookieName, Value: web})
		passwordResponse(t, s, r, 401)
	}
	r := httptest.NewRequest("GET", "https://panel.test/v1/admin/config", nil)
	r.Header.Set("Authorization", "Bearer "+api)
	passwordResponse(t, s, r, 401)
	if len(s.adminSessions) != 0 || s.adminPassword != nil {
		t.Fatal("old administrative sessions or bootstrap verifier survived")
	}
	passwordBasic(t, s, testWebPass, 401)
	passwordBasic(t, s, changedAdminPassword, 200)
	if h := request("POST", "/admin/login", "application/x-www-form-urlencoded", form(testWebPass), 303); h.Get("Location") != "/admin/?error=invalid" || len(jar.Cookies(u)) != 0 {
		t.Fatal("old browser login survived")
	}
	apiBody, _ := json.Marshal(AdminLoginRequest{Username: testWebUser, Password: testWebPass})
	request("POST", "/v1/admin/login", "application/json", string(apiBody), 401)
	apiBody, _ = json.Marshal(AdminLoginRequest{Username: testWebUser, Password: changedAdminPassword})
	request("POST", "/v1/admin/login", "application/json", string(apiBody), 200)
	if h := request("POST", "/admin/login", "application/x-www-form-urlencoded", form(changedAdminPassword), 303); h.Get("Location") != "/admin/dashboard" || len(jar.Cookies(u)) != 1 {
		t.Fatal("new browser credential failed")
	}
	if !bytes.Equal(accountsBefore, read(s.path)) {
		t.Fatal("admin rotation altered an existing device inventory before any device poll")
	}
	devices, err := c.Devices(t.Context(), user.Token)
	if err != nil || len(devices.Devices) != 1 || devices.DeviceID != user.Snapshot.DeviceID {
		t.Fatal("desktop session or enrollment was changed")
	}
	cfgAfter, err := c.ClientConfig(t.Context())
	if err != nil || !reflect.DeepEqual(cfgBefore, cfgAfter) || !bytes.Equal(cfgFileBefore, read(s.runtime.path)) || !bytes.Equal(accountsBefore, read(s.path)) {
		t.Fatal("configuration or account directory changed during rotation")
	}
	cred, err := c.ICECredentials(t.Context(), user.Token)
	if err != nil || cred.Revision != cfgBefore.Revision {
		t.Fatal("desktop TURN credential issuance failed")
	}
	mac := hmac.New(sha1.New, []byte(strings.Repeat("t", 32)))
	_, _ = mac.Write([]byte(cred.Username))
	if cred.Credential != base64.StdEncoding.EncodeToString(mac.Sum(nil)) {
		t.Fatal("TURN signing secret changed")
	}
}
