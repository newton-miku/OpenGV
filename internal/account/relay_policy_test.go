package account

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRelayBandwidthUnitsAndBounds(t *testing.T) {
	for raw, want := range map[string]uint32{
		"0": 0, "125000": 1000, "125124": 1000, "125125": 1001,
		"1500000": 12000, "24999999": 199999, "25000000": 200000,
	} {
		limit, err := ParseRelayBandwidth(raw)
		if err != nil || limit.Kbps() != want {
			t.Errorf("%q B/s: got %d kbit/s, err=%v; want %d", raw, limit.Kbps(), err, want)
		}
	}
	for _, bad := range []string{"", "-1", "1", "124999", "25000001", "4294967296", "0125000", "+125000", "1.5e6", "1500k", " 125000", "125000 "} {
		if _, err := ParseRelayBandwidth(bad); err == nil {
			t.Errorf("accepted unsupported %q B/s", bad)
		}
	}
}

func testRelayBandwidth(t *testing.T) RelayBandwidth {
	t.Helper()
	limit, err := ParseRelayBandwidth("1500000")
	if err != nil {
		t.Fatal(err)
	}
	return limit
}

func TestRelayGrantHeaderValidation(t *testing.T) {
	for _, tc := range []struct {
		values []string
		want   uint32
		bad    bool
	}{
		{nil, 0, false}, {[]string{"0"}, 0, false}, {[]string{"1000"}, 1000, false},
		{[]string{"12000"}, 12000, false}, {[]string{"200000"}, 200000, false},
		{[]string{""}, 0, true}, {[]string{"999"}, 0, true}, {[]string{"200001"}, 0, true},
		{[]string{"-1"}, 0, true}, {[]string{"012000"}, 0, true}, {[]string{"12000, 12000"}, 0, true},
		{[]string{"12000", "12000"}, 0, true}, {[]string{"12000", "200000"}, 0, true},
	} {
		h := make(http.Header)
		for _, v := range tc.values {
			h.Add(relayMaxKbpsHeader, v)
		}
		v := ViewInvitation{State: ViewAccepted}
		d := DesktopInvitation{ViewInvitation: v, Admitted: true, RelayMaxKbps: 1700}
		g := ViewGrant{ViewInvitation: v, Sharing: true, RelayMaxKbps: 1700}
		for _, out := range []any{&d, &g} {
			err := readRelayGrantHeader(h, out)
			if (tc.bad && !errors.Is(err, ErrService)) || (!tc.bad && err != nil) {
				t.Fatalf("values=%q: unexpected grant error %v", tc.values, err)
			}
		}
		if !tc.bad && (d.RelayMaxKbps != tc.want || g.RelayMaxKbps != tc.want) {
			t.Fatalf("values=%q: desktop=%d viewing=%d want=%d", tc.values, d.RelayMaxKbps, g.RelayMaxKbps, tc.want)
		}
	}
	h := make(http.Header)
	h.Set(relayMaxKbpsHeader, "12000")
	var d DesktopInvitation
	var g ViewGrant
	for _, out := range []any{&d, &g, &ICECredentials{}} {
		if err := readRelayGrantHeader(h, out); err != nil {
			t.Fatal(err)
		}
	}
	if d.RelayMaxKbps != 0 || g.RelayMaxKbps != 0 {
		t.Fatal("non-grant consumed response metadata")
	}
}

// The local TLS fixture receives a client-supplied header on every request.
// It must never choose the returned limit or make it appear on unrelated roles.
func relayWire(t *testing.T, c *Client, method, path, token string, body io.Reader, wantStatus int, wantCap string) []byte {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, c.origin+path, body)
	if err != nil {
		t.Fatal("failed to create local fixture request")
	}
	req.Header.Set(relayMaxKbpsHeader, "200000")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		t.Fatal("local TLS fixture request failed")
	}
	defer res.Body.Close()
	vs := res.Header.Values(relayMaxKbpsHeader)
	if res.StatusCode != wantStatus || (wantCap == "" && len(vs) != 0) || (wantCap != "" && (len(vs) != 1 || vs[0] != wantCap)) || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("broker HTTP=%d, metadata=%q; want HTTP=%d, metadata=%q", res.StatusCode, vs, wantStatus, wantCap)
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<16))
	if err != nil {
		t.Fatal("local TLS fixture read failed")
	}
	return raw
}

type legacyRelayDesktop struct {
	ViewInvitation
	Access      DesktopAccess `json:"access,omitempty"`
	IDKey       string        `json:"idKey,omitempty"`
	SenderKey   string        `json:"senderKey,omitempty"`
	PasswordBox string        `json:"passwordBox,omitempty"`
	Mode        DesktopMode   `json:"mode"`
	Admitted    bool          `json:"admitted,omitempty"`
}

type legacyRelayView struct {
	ViewInvitation
	Sharing bool `json:"sharing"`
}

// Freeze the old strict body shape on the new broker, then replay that exact
// body (no header) from a pre-policy broker to the current account client.
func assertMixedRelayGrant(t *testing.T, c *Client, path, id, token string, desktop bool) {
	t.Helper()
	raw := relayWire(t, c, http.MethodGet, path, token, nil, http.StatusOK, "12000")
	var old any = new(legacyRelayView)
	if desktop {
		old = new(legacyRelayDesktop)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(old); err != nil || dec.Decode(new(any)) != io.EOF {
		t.Fatal("new broker broke the old strict grant body")
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(raw)
	}))
	defer srv.Close()
	api := &Client{origin: srv.URL, http: srv.Client()}
	if desktop {
		v, err := api.DesktopInvitation(t.Context(), token, id)
		if err != nil || !v.Admitted || v.RelayMaxKbps != 0 {
			t.Fatal("current client mishandled old desktop grant")
		}
	} else {
		v, err := api.ViewSharing(t.Context(), token, id)
		if err != nil || !v.Sharing || v.RelayMaxKbps != 0 {
			t.Fatal("current client mishandled old viewing grant")
		}
	}
}

func TestRelayViewGrantSurvivesCredentialRotation(t *testing.T) {
	limit := testRelayBandwidth(t)
	s, c, advance := setupViewDirectoryWithRelay(t, limit)
	ctx := t.Context()
	// A loopback broker issues real, independently expiring HMAC credentials.
	// The TURN address is never dialed; only the REST issuance path is exercised.
	s.mu.Lock()
	s.turnSecret = []byte(NewSecret())
	s.runtime.config = ClientConfig{Revision: 1, UpdatedAt: s.now().UTC(), ICE: RuntimeICEConfig{TURN: "127.0.0.1:3478", TURNEnabled: true, CredentialTTLSeconds: minTURNCredentialTTL}}
	s.mu.Unlock()
	a := testLogin(t, c, "alice", NewSecret(), "Viewer")
	b := testLogin(t, c, "alice", NewSecret(), "Sharing PC")
	third := testLogin(t, c, "alice", NewSecret(), "Third PC")
	expectViewError(t, nil, c.SetViewReceiver(ctx, b.Token, true))
	v, err := c.CreateViewInvitation(ctx, a.Token, b.Snapshot.DeviceID, newTestViewKey(t))
	expectViewError(t, nil, err)
	path := viewInvitations + "/" + v.ID + "/sharing"
	relayWire(t, c, http.MethodGet, path, b.Token, nil, http.StatusConflict, "")
	_, err = c.DecideViewInvitation(ctx, b.Token, v.ID, true, newTestViewKey(t))
	expectViewError(t, nil, err)
	expectViewError(t, nil, c.PublishViewSignal(ctx, a.Token, v.ID, ViewOffer, "Zg"))
	expectViewError(t, nil, c.PublishViewSignal(ctx, b.Token, v.ID, ViewAnswer, "YQ"))
	relayWire(t, c, http.MethodPost, path, b.Token, strings.NewReader(`{"relayMaxKbps":200000}`), http.StatusBadRequest, "")
	grant, err := c.ConfirmViewSharing(ctx, b.Token, v.ID)
	if err != nil || grant.RelayMaxKbps != limit.Kbps() || !grant.Sharing {
		t.Fatal("sharing PC did not get the configured view-only grant")
	}
	relayWire(t, c, http.MethodPost, path, b.Token, nil, http.StatusOK, "12000")
	assertMixedRelayGrant(t, c, path, v.ID, b.Token, false)
	relayWire(t, c, http.MethodGet, path, a.Token, nil, http.StatusOK, "")
	relayWire(t, c, http.MethodGet, path, third.Token, nil, http.StatusNotFound, "")
	relayWire(t, c, http.MethodGet, "/v1/client-config", "", nil, http.StatusOK, "")
	relayWire(t, c, http.MethodPost, "/v1/ice/credentials", b.Token, nil, http.StatusOK, "")
	_, err = c.AdmitDesktopInvitation(ctx, b.Token, v.ID)
	expectViewError(t, ErrDesktopUnavailable, err)
	first, err := c.ICECredentials(ctx, b.Token)
	expectViewError(t, nil, err)
	for i := time.Duration(0); i <= minTURNCredentialTTL*time.Second; i += ViewReceiverHeartbeat {
		advance(ViewReceiverHeartbeat)
		expectViewError(t, nil, c.SetViewReceiver(ctx, b.Token, true))
	}
	fresh, err := c.ICECredentials(ctx, b.Token)
	expectViewError(t, nil, err)
	if !s.now().After(first.ExpiresAt) || !fresh.ExpiresAt.After(s.now()) || fresh.Username == first.Username || fresh.Credential == first.Credential {
		t.Fatal("TURN REST credentials did not expire and rotate independently")
	}
	recheck, err := c.ViewSharing(ctx, b.Token, v.ID)
	if err != nil || recheck != grant {
		t.Fatal("credential refresh changed the broker admission, cap or expiry")
	}
	expectViewError(t, nil, c.CancelViewInvitation(ctx, b.Token, v.ID))
	relayWire(t, c, http.MethodGet, path, b.Token, nil, http.StatusNotFound, "")
}
