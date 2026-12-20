package account

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestQRLoginDisabledAndWire(t *testing.T) {
	db, err := OpenServer(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	c := newTestClient(t, db)
	if _, err := c.StartQRLogin(t.Context(), NewSecret(), "Desktop"); !errors.Is(err, ErrQRLoginUnavailable) {
		t.Fatalf("QR available by default: %v", err)
	}
	if err := db.EnableQRLogin(); err != nil {
		t.Fatal(err)
	}
	secret := NewSecret()
	body := `{"installation":"` + secret + `","deviceName":"Desktop"}`
	for _, tc := range []struct {
		body, header, query string
		plain               bool
		status              int
	}{
		{body, "Origin", "", false, 400},
		{body, "Sec-Fetch-Site", "", false, 400},
		{body, "Authorization", "", false, 400},
		{body, "", "?x=y", false, 400},
		{body, "", "", true, 400},
		{body, "Content-Encoding", "", false, 415},
		{body, "Content-Type", "", false, 415},
		{body + body, "", "", false, 400},
		{strings.Replace(body, "Desktop", `a\u202eb`, 1), "", "", false, 400},
		{strings.Replace(body, "Desktop", `a","deviceName":"b`, 1), "", "", false, 400},
		{strings.Replace(body, "Desktop", `a","username":"other`, 1), "", "", false, 400},
		{strings.Repeat(" ", maxRequest+1), "", "", false, 413},
		{body, "", "", false, 200},
	} {
		req := httptest.NewRequest("POST", "https://account.test"+qrLoginPrefix+"start"+tc.query, strings.NewReader(tc.body))
		if tc.plain {
			req.TLS = nil
		}
		req.Header.Set("Content-Type", "application/json")
		if tc.header != "" {
			req.Header.Add(tc.header, secret)
		}
		w := httptest.NewRecorder()
		db.ServeHTTP(w, req)
		if w.Code != tc.status || w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), secret) || (tc.status != 200 && w.Body.Len() != 0) {
			t.Fatalf("unexpected response or disclosure: HTTP %d (want %d)", w.Code, tc.status)
		}
	}
}

func TestQRLoginClientBoundaries(t *testing.T) {
	_, c, _ := qrTestServer(t, "alice")
	ctx := t.Context()
	token := testLogin(t, c, "alice", NewSecret(), "phone").Token
	ticket := qrStart(t, c, NewSecret())
	preview := qrInspect(t, c, token, ticket)
	foreign, err := NewClient("https://other.invalid", false)
	if err != nil {
		t.Fatal(err)
	}
	blocked := accountTestRoundTrip(func(*http.Request) (*http.Response, error) {
		t.Fatal("unexpected network request")
		return nil, ErrService
	})
	foreign.http.Transport = blocked
	qrExpectPoll(t, foreign, ticket, "", ErrQRLoginInvalid)
	if _, err := foreign.ApproveQRLogin(ctx, token, preview); !errors.Is(err, ErrQRLoginInvalid) {
		t.Fatal("review changed origin")
	}
	c.http.Transport = blocked
	for _, bad := range []string{
		"", " " + ticket.Payload, ticket.Payload + "\n", ticket.Payload + "=", "https://other.invalid/" + ticket.Payload,
		ticket.Payload + "?origin=other", qrLoginPayloadPrefix + strings.Repeat("A", 21) + "B", qrLoginPayloadPrefix + token,
	} {
		if _, err := c.InspectQRLogin(ctx, token, bad); !errors.Is(err, ErrQRLoginInvalid) {
			t.Fatal("invalid scanner input")
		}
	}
	for _, tc := range []struct {
		status int
		body   string
		want   error
	}{
		{405, token, ErrQRLoginUnavailable}, {307, token, ErrService}, {500, token, ErrService},
		{200, `{"code":"123456","code":"012345"}`, ErrService}, {200, `{"code":123456}`, ErrService},
		{200, `{"code":"012345"}`, nil},
	} {
		calls := 0
		c.http.Transport = accountTestRoundTrip(func(req *http.Request) (*http.Response, error) {
			calls++
			if calls != 1 || req.URL.Path != qrLoginPrefix+"approve" || req.URL.RawQuery != "" || req.Header.Get("Authorization") != "Bearer "+token {
				t.Fatal("misdirected request or replay")
			}
			return &http.Response{StatusCode: tc.status, Header: http.Header{"Content-Type": {"application/json"}, "Location": {"https://other.invalid/"}}, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
		})
		code, err := c.ApproveQRLogin(ctx, token, preview)
		if calls != 1 || err != tc.want || (err == nil && code != "012345") || (err != nil && code != "") {
			t.Fatalf("bad handling of status %d", tc.status)
		}
	}
}

func TestQRLoginBounds(t *testing.T) {
	_, c, advance := qrTestServer(t, "")
	ctx := t.Context()
	install := NewSecret()
	a := qrStart(t, c, install)
	qrStart(t, c, install)
	busy := func(install string) {
		t.Helper()
		ticket, err := c.StartQRLogin(ctx, install, "desktop")
		if !errors.Is(err, ErrBusy) || ticket.Payload != "" {
			t.Fatal("expected capacity rejection")
		}
	}
	busy(install)
	for range 3 {
		qrExpectPoll(t, c, a, QRLoginPending, nil)
	}
	qrExpectPoll(t, c, a, "", ErrBusy)
	for range 3 {
		qrStart(t, c, NewSecret())
	}
	busy(NewSecret())
	advance(qrLoginTTL)
	qrExpectPoll(t, c, a, "", ErrQRLoginGone)
	qrStart(t, c, install)
}

func TestQRLoginLocalDeadline(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	ahead, behind := now.Add(3*time.Hour), now.Add(-3*time.Hour)
	for _, tc := range []struct {
		name, date  string
		expires     time.Time
		left        time.Duration
		useAbsolute bool
	}{
		{"desktop fast", behind.Format(http.TimeFormat), behind.Add(qrLoginTTL), qrLoginTTL - time.Second, false},
		{"desktop slow", ahead.Format(http.TimeFormat), ahead.Add(21500 * time.Millisecond), 20500 * time.Millisecond, false},
		{"already expired", ahead.Format(http.TimeFormat), ahead.Add(-time.Second), 0, false},
		{"rounding boundary", ahead.Format(http.TimeFormat), ahead.Add(time.Second), 0, false},
		{"bounded", ahead.Format(http.TimeFormat), ahead.Add(time.Hour), qrLoginTTL, false},
		{"no date", "", now.Add(30 * time.Second), 0, true},
		{"invalid date", "invalid", now.Add(30 * time.Second), 0, true},
		{"no date bounded", "", ahead, qrLoginTTL, false},
		{"no date expired", "", behind, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := NewClient("https://accounts.example.test", false)
			if err != nil {
				t.Fatal(err)
			}
			var received time.Time
			c.http.Transport = accountTestRoundTrip(func(req *http.Request) (*http.Response, error) {
				received = time.Now()
				header := http.Header{"Content-Type": {"application/json"}}
				if tc.date != "" {
					header.Set("Date", tc.date)
				}
				body := fmt.Sprintf(`{"requestId":%q,"accessToken":%q,"expiresAt":%q}`,
					strings.Repeat("A", 22), NewSecret(), tc.expires.Format(time.RFC3339Nano))
				return &http.Response{StatusCode: http.StatusOK, Header: header, Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			install := NewSecret()
			before := time.Now()
			ticket, deadline, err := c.StartQRLoginWithDeadline(t.Context(), install, "desktop")
			if err != nil || ticket.Payload == "" || !ticket.ExpiresAt.Equal(tc.expires) {
				t.Fatalf("start failed or changed server expiry: %v", err)
			}
			if tc.useAbsolute {
				if !deadline.Equal(tc.expires) {
					t.Fatal("legacy response lost its original expiry")
				}
			} else if deadline.Before(before.Add(tc.left)) || deadline.After(received.Add(tc.left)) {
				t.Fatalf("local deadline not based on request start: got %v, want %v", deadline.Sub(before), tc.left)
			}
		})
	}
}
