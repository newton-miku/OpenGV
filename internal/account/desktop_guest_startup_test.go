package account

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestStartupGuestRetry(t *testing.T) {
	for _, tc := range []struct {
		name     string
		statuses []int
		after    bool
		want     int
	}{
		{"offline then gateway then online", []int{0, 502, 200}, false, 3},
		{"retry limit", []int{503, 504, 503}, false, 3},
		{"respect retry after", []int{503}, true, 1},
		{"legacy", []int{404}, false, 1},
		{"blocked", []int{403}, false, 1},
		{"rate limit", []int{429}, false, 1},
		{"unauthorized", []int{401}, false, 1},
		{"malformed success", []int{200}, false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, _ := NewClient("https://example.test", false)
				key := newTestViewKey(t)
				calls := 0
				c.http.Transport = accountTestRoundTrip(func(r *http.Request) (*http.Response, error) {
					defer r.Body.Close()
					b, err := io.ReadAll(r.Body)
					if err != nil || string(b) != `{"idKey":"`+key.Public()+`"}` || r.URL.Path != guestIdentityPath || r.Method != "POST" || r.Header.Get("Authorization") != "" {
						t.Fatal("unexpected reservation")
					}
					if calls >= len(tc.statuses) {
						t.Fatal("extra lookup")
					}
					status := tc.statuses[calls]
					calls++
					if status == 0 {
						return nil, &net.OpError{Op: "dial", Err: errors.New("offline")}
					}
					h := make(http.Header)
					if tc.after {
						h.Set("Retry-After", "120")
					}
					body := "{}"
					if status == 200 && calls > 1 {
						body = `{"deviceId":"123456789"}`
					}
					return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(body))}, nil
				})
				start := time.Now()
				id, err := c.StartupGuestDeviceID(t.Context(), key)
				success := tc.statuses[len(tc.statuses)-1] == 200 && tc.want > 1
				if calls != tc.want || success != (id == "123456789" && err == nil) || (!success && err == nil) {
					t.Fatalf("calls=%d err=%v", calls, err)
				}
				if tc.want == 3 && time.Since(start) != 7*time.Second {
					t.Fatal("unexpected backoff")
				}
			})
		})
	}
}

func TestStartupGuestRetryCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	c, _ := NewClient("https://example.test", false)
	calls := 0
	c.http.Transport = accountTestRoundTrip(func(r *http.Request) (*http.Response, error) {
		r.Body.Close()
		calls++
		cancel()
		return nil, io.EOF
	})
	if _, err := c.StartupGuestDeviceID(ctx, newTestViewKey(t)); !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatal(err, calls)
	}
}
