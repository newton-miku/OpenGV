package account

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestReserveGuestDeviceIDWire(t *testing.T) {
	s, _, _ := setupViewDirectory(t)
	expectViewError(t, nil, s.EnableGuestDesktop())
	key := newTestViewKey(t).Public()
	body := fmt.Sprintf(`{"idKey":%q}`, key)
	for _, tc := range []struct {
		name, method, path, token, body string
		want                            int
	}{
		{"method", "PUT", guestIdentityPath, "", body, 405},
		{"query", "POST", guestIdentityPath + "?token=fixture", "", body, 400},
		{"bearer", "POST", guestIdentityPath, NewSecret(), body, 400},
		{"no key", "POST", guestIdentityPath, "", `{}`, 400},
		{"bad key", "POST", guestIdentityPath, "", `{"idKey":"123456789"}`, 400},
		{"zero key", "POST", guestIdentityPath, "", `{"idKey":"` + strings.Repeat("A", 43) + `"}`, 400},
		{"null", "POST", guestIdentityPath, "", `{"idKey":null}`, 400},
		{"unknown field", "POST", guestIdentityPath, "", fmt.Sprintf(`{"idKey":%q,"deviceId":"123456789"}`, key), 400},
		{"duplicate", "POST", guestIdentityPath, "", fmt.Sprintf(`{"idKey":%q,"idKey":%q}`, key, key), 400},
		{"wrong case", "POST", guestIdentityPath, "", fmt.Sprintf(`{"IdKey":%q}`, key), 400},
		{"trailing", "POST", guestIdentityPath, "", body + `{}`, 400},
		{"oversized", "POST", guestIdentityPath, "", body + strings.Repeat(" ", maxRequest), 413},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := moderationRequest(s, tc.method, tc.path, tc.token, tc.body)
			if w.Code != tc.want {
				t.Fatalf("status %d, want %d", w.Code, tc.want)
			}
		})
	}
	r := httptest.NewRequest("POST", guestIdentityPath, strings.NewReader(body))
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != http.StatusUnsupportedMediaType {
		t.Fatal("accepted non-JSON content type")
	}
	r = httptest.NewRequest("POST", guestIdentityPath, strings.NewReader(body))
	r.ContentLength = -1
	r.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != http.StatusBadRequest || len(s.guestDeviceBindings.IDsInUse()) != 0 {
		t.Fatal("rejected requests changed the binding table or accepted unknown-length body")
	}
	w = moderationRequest(s, "POST", guestIdentityPath, "", body)
	var fields map[string]string
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &fields) != nil || len(fields) != 1 || !validDeviceID(fields["deviceId"]) {
		t.Fatal("reservation did not return exactly one public device ID")
	}
}

func TestReserveGuestDeviceIDPolicy(t *testing.T) {
	s, _, _ := setupViewDirectory(t)
	expectViewError(t, nil, s.EnableGuestDesktop())
	body := fmt.Sprintf(`{"idKey":%q}`, newTestViewKey(t).Public())
	ipRule, ok := normalizeRiskRule(riskInput{Kind: "ip", Value: "192.0.2.10"}, s.now())
	if !ok {
		t.Fatal("invalid fixture rule")
	}
	s.mu.Lock()
	s.risk.rules = []riskRule{ipRule}
	s.mu.Unlock()
	w := moderationRequest(s, "POST", guestIdentityPath, "", body)
	if w.Code != 403 || w.Header().Get(riskPolicyHeader) != "blocked" || len(s.guestDeviceBindings.IDsInUse()) != 0 {
		t.Fatal("peer policy did not veto allocation before persistence")
	}
	w = profileTestRequest(s, "POST", guestIdentityPath, "", body, "192.0.2.11:12345")
	var res guestIdentityResponse
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &res) != nil || !validDeviceID(res.DeviceID) {
		t.Fatal("non-blocked fixture failed to reserve")
	}
	s.mu.Lock()
	s.risk.rules = append(s.risk.rules, riskRule{Kind: "device", Value: res.DeviceID})
	s.mu.Unlock()
	w = profileTestRequest(s, "POST", guestIdentityPath, "", body, "192.0.2.11:12345")
	if w.Code != 403 || w.Header().Get(riskPolicyHeader) != "blocked" || w.Body.Len() != 0 {
		t.Fatal("reservation exposed a policy-blocked device ID")
	}
}

func TestReserveGuestDeviceIDGlobalRate(t *testing.T) {
	s, _, advance := setupViewDirectory(t)
	expectViewError(t, nil, s.EnableGuestDesktop())
	body := fmt.Sprintf(`{"idKey":%q}`, newTestViewKey(t).Public())
	for i := 1; i <= 12; i++ {
		peer := fmt.Sprintf("192.0.2.%d:12345", i)
		w := profileTestRequest(s, "POST", guestIdentityPath, "", body, peer)
		if w.Code != 200 {
			t.Fatalf("peer %d before global limit: %d", i, w.Code)
		}
	}
	extra := fmt.Sprintf(`{"idKey":%q}`, newTestViewKey(t).Public())
	w := profileTestRequest(s, "POST", guestReceiverPath, "", extra, "192.0.2.13:12345")
	if w.Code != 429 || len(s.guestDeviceBindings.IDsInUse()) != 1 {
		t.Fatal("guest receiver did not share reservations' global rate budget")
	}
	advance(time.Second)
	w = profileTestRequest(s, "POST", guestIdentityPath, "", extra, "192.0.2.13:12345")
	if w.Code != 200 || len(s.guestDeviceBindings.IDsInUse()) != 2 {
		t.Fatal("global reservation budget did not refill")
	}
}

func TestReserveGuestDeviceIDClientValidation(t *testing.T) {
	c, err := NewClient("https://accounts.example.test", false)
	expectViewError(t, nil, err)
	key := newTestViewKey(t)
	var calls int
	var response string
	c.http.Transport = accountTestRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		body, err := io.ReadAll(r.Body)
		want := fmt.Sprintf(`{"idKey":%q}`, key.Public())
		if err != nil || r.Method != "POST" || r.URL.Path != guestIdentityPath || string(body) != want || len(r.Header.Values("Authorization")) != 0 {
			t.Fatal("client did not send exactly the public installation key to the dedicated route")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(response))}, nil
	})
	for _, invalid := range []*ViewKey{nil, {}} {
		id, err := c.ReserveGuestDeviceID(t.Context(), invalid)
		expectViewError(t, ErrDesktopConflict, err)
		if calls != 0 || id != "" {
			t.Fatal("client sent an invalid key")
		}
	}
	for _, response = range []string{`{}`, `{"deviceId":"012345678"}`, `{"deviceId":"123 456789"}`,
		`{"deviceId":123456789}`, `{"deviceId":"123456789","token":"unexpected"}`, `{"deviceId":"123456789","deviceId":"123456788"}`} {
		id, err := c.ReserveGuestDeviceID(t.Context(), key)
		expectViewError(t, ErrService, err)
		if id != "" {
			t.Fatal("client displayed an invalid response")
		}
	}
	response = `{"deviceId":"123456789"}`
	id, err := c.ReserveGuestDeviceID(t.Context(), key)
	expectViewError(t, nil, err)
	if id != "123456789" {
		t.Fatalf("got %q, want public ID", id)
	}
}
