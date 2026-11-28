package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"opengv/internal/account"
)

func TestDesktopPresenceStartsAfterFirstFrameAndStopsAtCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		first := make(chan struct{})
		done := make(chan struct{})
		calls := make(chan time.Time, 5)
		go func() {
			defer close(done)
			runDesktopPresence(ctx, first, func(context.Context) (bool, error) {
				calls <- time.Now()
				return true, nil
			})
		}()
		synctest.Wait()
		time.Sleep(2 * desktopPresenceInterval)
		synctest.Wait()
		if len(calls) != 0 {
			t.Fatal("heartbeat sent before first frame")
		}
		close(first)
		synctest.Wait()
		if len(calls) != 1 {
			t.Fatalf("got %d reports after first frame, want 1", len(calls))
		}
		firstAt := <-calls
		time.Sleep(desktopPresenceInterval)
		synctest.Wait()
		if len(calls) != 1 {
			t.Fatalf("got %d reports during next interval, want 1", len(calls))
		}
		if d := (<-calls).Sub(firstAt); d != desktopPresenceInterval {
			t.Fatalf("heartbeat interval = %v", d)
		}
		cancel()
		<-done
	})
}

func TestDesktopPresenceNoFrameOrUnsupported(t *testing.T) {
	for _, firstFrame := range []bool{false, true} {
		name := "cancel before frame"
		if firstFrame {
			name = "stop after old broker response"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				first := make(chan struct{})
				var calls int
				if firstFrame {
					close(first)
				} else {
					cancel()
				}
				runDesktopPresence(ctx, first, func(context.Context) (bool, error) {
					calls++
					return false, nil
				})
				want := 0
				if firstFrame {
					want = 1
				}
				if calls != want {
					t.Fatalf("got %d reports, want %d", calls, want)
				}
			})
		})
	}
}

func TestDesktopPresenceObserverNeverJoinsHTTP(t *testing.T) {
	started, cancelled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		close(started)
		select {
		case <-r.Context().Done():
			close(cancelled)
		case <-release:
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	defer close(release)
	api, err := account.NewClient(server.URL, true)
	if err != nil {
		t.Fatal(err)
	}
	grant := account.DesktopInvitation{ViewInvitation: account.ViewInvitation{ID: account.NewSecret(), State: account.ViewAccepted}}
	token := account.NewSecret()
	if desktopPresenceObserver(api, token, grant) != nil {
		t.Fatal("observer installed before admission")
	}
	grant.Admitted = true
	observe := desktopPresenceObserver(api, token, grant)
	first := make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	observed := make(chan error, 1)
	go func() { observed <- observe(ctx, first) }()
	select {
	case err := <-observed:
		if err != nil || calls.Load() != 0 {
			t.Fatalf("observer returned %v with %d reports before first frame", err, calls.Load())
		}
	case <-time.After(time.Second):
		t.Fatal("observer blocked setup before first frame")
	}
	close(first)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("no asynchronous request after first frame")
	}
	cancel()
	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("playback cancellation did not cancel the in-flight heartbeat")
	}
}
