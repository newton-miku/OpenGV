package account

import (
	"context"
	"errors"
	"io"
	"net/http"
	"testing"
	"time"
)

type accountTestRoundTrip func(*http.Request) (*http.Response, error)

func (f accountTestRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

type accountTestRead func([]byte) (int, error)

func (f accountTestRead) Read(b []byte) (int, error) { return f(b) }

func TestAccountClientRequestContextErrors(t *testing.T) {
	for _, tc := range []struct {
		name                string
		body                bool
		cancelDuringRequest bool
		expired             bool
		want                error
	}{
		{name: "cancel before headers", cancelDuringRequest: true, want: context.Canceled},
		{name: "cancel during body", body: true, cancelDuringRequest: true, want: context.Canceled},
		{name: "expired caller deadline", expired: true, want: context.DeadlineExceeded},
		{name: "transport failure", want: ErrService},
		{name: "truncated body", body: true, want: ErrService},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := NewClient("https://accounts.example.test", false)
			if err != nil {
				t.Fatal(err)
			}
			var ctx context.Context
			var cancel context.CancelFunc
			if tc.expired {
				ctx, cancel = context.WithDeadline(t.Context(), time.Time{})
			} else {
				ctx, cancel = context.WithCancel(t.Context())
			}
			defer cancel()
			c.http.Transport = accountTestRoundTrip(func(r *http.Request) (*http.Response, error) {
				fail := func() error {
					if tc.cancelDuringRequest {
						cancel()
					}
					if err := r.Context().Err(); err != nil {
						return err
					}
					return io.ErrUnexpectedEOF
				}
				if !tc.body {
					return nil, fail()
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(accountTestRead(func([]byte) (int, error) { return 0, fail() })),
				}, nil
			})
			if _, err := c.IncomingDesktopInvitations(ctx, NewSecret()); !errors.Is(err, tc.want) {
				t.Fatalf("inbox request: got %v; want %v", err, tc.want)
			}
		})
	}
}
