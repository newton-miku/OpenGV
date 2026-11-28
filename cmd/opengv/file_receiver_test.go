package main

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"opengv/internal/account"
	"opengv/internal/desktopui"
)

// Exercise the production invitation loop and two enrolled devices against a
// local broker. The exchange callback only compares key material in memory;
// no transport, file picker, filesystem export or desktop handler is installed.
func TestAccountFileReceiverConsentLoopback(t *testing.T) {
	t.Setenv("OGV_DESKTOP_TEST_SERVER", "")
	for _, action := range []string{"stop before visible", "withdraw before visible", "local stop", "sender withdraw"} {
		t.Run(action, func(t *testing.T) { checkFileReceiverLifecycle(t, action) })
	}
}

func checkFileReceiverLifecycle(t *testing.T, action string) {
	t.Helper()
	// Each scenario uses its own local broker with unmodified invitation limits.
	_, api, a, b, _ := setupDesktopAppFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	var workers sync.WaitGroup
	defer func() { cancel(); workers.Wait() }()
	type update struct {
		state desktopReceiverState
		ready chan struct{}
	}
	type exchange struct {
		invitation account.FileInvitation
		secret     [32]byte
	}
	updates := make(chan update, 32)
	entered := make(chan exchange, 1)
	ended := make(chan error, 1)
	var calls atomic.Int32
	r := &desktopReceiver{api: api, login: desktopLogin{b.Token, b.Snapshot.DeviceID}, mode: account.DesktopTrusted, decisions: make(chan desktopDecision, 1),
		files: func(c context.Context, f account.FileInvitation, secret [32]byte) error {
			calls.Add(1)
			select {
			case entered <- exchange{f, secret}:
			case <-c.Done():
				return context.Cause(c)
			}
			<-c.Done()
			err := context.Cause(c)
			ended <- err
			return err
		},
	}
	runner, stopRunner := context.WithCancel(ctx)
	defer stopRunner()
	done := make(chan error, 1)
	workers.Go(func() {
		done <- r.run(runner, func(s desktopReceiverState, ready chan struct{}) {
			select {
			case updates <- update{s, ready}:
			case <-runner.Done():
			}
		})
	})
	awaitDesktopFixture(t, ctx, updates, "receiver registered")
	invite := func() (account.FileInvitation, *account.ViewKey, *desktopui.AssistanceRequest) {
		t.Helper()
		k, err := account.NewViewKey()
		if err != nil {
			t.Fatal(err)
		}
		f, err := api.CreateFileInvitation(ctx, a.Token, b.Snapshot.DeviceID, k)
		if err != nil {
			t.Fatal(err)
		}
		for {
			u := awaitDesktopFixture(t, ctx, updates, "fresh file prompt in trusted desktop mode")
			if u.state.active != nil {
				t.Fatal("file invitation started without local consent")
			}
			if q := u.state.request; q != nil {
				if !q.Public || !q.FilesOnly || q.WatchOnly || q.ByID || q.Peer != desktopPeerLabel(f.Sender) {
					t.Fatal("wrong file prompt or peer")
				}
				return f, k, q
			}
		}
	}
	decide := func(q *desktopui.AssistanceRequest, allow bool) {
		t.Helper()
		for !q.Decide(allow) {
			if err := desktopWait(ctx, time.Millisecond); err != nil {
				t.Fatal(err)
			}
		}
	}
	idle := func(stage string) {
		t.Helper()
		for {
			u := awaitDesktopFixture(t, ctx, updates, stage)
			if u.state.active == nil && u.state.request == nil {
				return
			}
		}
	}
	checkPending := func(f account.FileInvitation) {
		t.Helper()
		v, err := api.FileInvitation(ctx, a.Token, f.ID)
		if err != nil || v.State != account.ViewPending || v.SenderKey != "" || v.ReceiverKey != "" {
			t.Fatalf("expected pending file invitation without keys: state=%v err=%v", v.State, err)
		}
	}
	var old *desktopui.AssistanceRequest
	if action == "stop before visible" {
		var first account.FileInvitation
		first, _, old = invite()
		decide(old, false)
		// The first update dismisses the prompt; the second is the broker decision.
		idle("decline started")
		idle("local decline completed")
		v, err := api.FileInvitation(ctx, a.Token, first.ID)
		if err != nil || v.State != account.ViewDeclined || calls.Load() != 0 {
			t.Fatalf("decline: state=%v calls=%d err=%v", v.State, calls.Load(), err)
		}
		if err = api.CancelFileInvitation(ctx, a.Token, first.ID); err != nil {
			t.Fatal(err)
		}
	}
	f, k, q := invite()
	before := calls.Load()
	if action == "stop before visible" {
		// A callback retained from an earlier prompt and current-ID decisions
		// for either other scope must leave the current *prompt* in place.
		decide(old, true)
		for _, ref := range []incomingRef{{id: f.ID, kind: incomingControl}, {id: f.ID, kind: incomingView}, {}, {}} {
			select {
			case r.decisions <- desktopDecision{ref: ref, allow: true}:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
		select {
		case <-updates:
			t.Fatal("stale or wrong-scope decision dismissed file prompt")
		default:
		}
	}
	checkPending(f)
	decide(q, true)
	var u update
	for u.ready == nil {
		u = awaitDesktopFixture(t, ctx, updates, "local file stop action")
	}
	actionCtx, s := u.state.active.ctx, u.state.active.session
	if actionCtx.Err() != nil || !s.FilesOnly || !s.Public || s.ByID || s.WatchOnly || s.Disconnect == nil || s.Peer != q.Peer || calls.Load() != before {
		t.Fatal("missing file-only stop action or early exchange")
	}
	checkPending(f) // withholding the UI acknowledgement also holds broker acceptance
	switch action {
	case "stop before visible":
		s.Disconnect()
		close(u.ready)
	case "withdraw before visible":
		if err := api.CancelFileInvitation(ctx, a.Token, f.ID); err != nil {
			t.Fatal(err)
		}
		close(u.ready)
	default:
		close(u.ready)
		x := awaitDesktopFixture(t, ctx, entered, "file callback after visible acceptance")
		seen, err := api.FileInvitation(ctx, a.Token, f.ID)
		if err != nil {
			t.Fatal(err)
		}
		want, err := k.DeriveFiles(seen)
		if err != nil || x.secret == ([32]byte{}) || want != x.secret || x.invitation != seen || !sameFilePair(f, seen) || seen.State != account.ViewAccepted {
			t.Fatal("exchange is not bound to this accepted file invitation")
		}
		if action == "local stop" {
			// The pending request context has ended; the indicator must still
			// survive a real elapsed-time refresh with a usable Stop action.
			for {
				tick := awaitDesktopFixture(t, ctx, updates, "elapsed update for live file indicator")
				if tick.state.active == nil {
					t.Fatal("file indicator vanished before Stop")
				}
				if tick.state.elapsed >= time.Second {
					if tick.state.active.session != s || tick.state.active.ctx.Err() != nil {
						t.Fatal("elapsed refresh lost the live Stop action")
					}
					break
				}
			}
			s.Disconnect()
		} else if err := api.CancelFileInvitation(ctx, a.Token, f.ID); err != nil {
			t.Fatal(err)
		}
		cause := awaitDesktopFixture(t, ctx, ended, "file callback stopped")
		expected := error(context.Canceled)
		if action == "sender withdraw" {
			expected = account.ErrFileUnavailable
		}
		if !errors.Is(cause, expected) {
			t.Fatalf("%s: callback ended with %v, want %v", action, cause, expected)
		}
	}
	idle("file session cleared: " + action)
	wantCount := before
	if action == "local stop" || action == "sender withdraw" {
		wantCount++
	}
	if calls.Load() != wantCount || actionCtx.Err() == nil {
		t.Fatalf("%s: calls=%d want=%d, indicator still live=%v", action, calls.Load(), wantCount, actionCtx.Err() == nil)
	}
	if _, err := api.FileInvitation(ctx, a.Token, f.ID); !errors.Is(err, account.ErrFileUnavailable) {
		t.Fatalf("%s: invitation survived: %v", action, err)
	}
	stopRunner()
	if err := awaitDesktopFixture(t, ctx, done, "receiver deregisters"); !errors.Is(err, context.Canceled) {
		t.Fatalf("shutdown: %v", err)
	}
	key, err := account.NewViewKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = api.CreateFileInvitation(ctx, a.Token, b.Snapshot.DeviceID, key); !errors.Is(err, account.ErrFileUnavailable) {
		t.Fatalf("file lease survived shutdown: %v", err)
	}
}
