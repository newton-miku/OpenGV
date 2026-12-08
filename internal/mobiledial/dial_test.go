package mobiledial

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"opengv/internal/account"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

func await[T any](t *testing.T, ctx context.Context, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-ctx.Done():
		t.Fatalf("fixture timed out: %v", ctx.Err())
		var zero T
		return zero
	}
}

func TestDialLoopback(t *testing.T) {
	for _, tc := range []struct {
		name, owner, method, password string
		access                        account.DesktopAccess
	}{
		{"directory-stop", "same", "directory", "", account.DesktopDirectory},
		{"signed-in-password-return", "other", "password", "fixture receiver password", account.DesktopIDPassword},
		{"guest-consent-revoke", "guest", "consent", "", account.DesktopIDAsk},
		{"guest-password-no-broker-admit", "guest", "password", "temporary fixture code", account.DesktopIDPassword},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := broker(t, tc.owner, account.RuntimeICEConfig{CredentialTTLSeconds: 60})
			ctx, stop := context.WithTimeout(t.Context(), 15*time.Second)
			dialCtx, cancelDial := context.WithCancel(ctx)
			var workers sync.WaitGroup
			defer func() { cancelDial(); stop(); workers.Wait() }()
			done := make(chan error, 1)
			active := make(chan *nat.DesktopPeer, 1)
			callbackErr := errors.New("fixture decoder stopped")
			var phases []string
			workers.Go(func() {
				done <- run(dialCtx, f.api, f.viewer.token, f.viewer.id, f.receiver.id, tc.method, tc.password,
					func(p string) { phases = append(phases, p) }, func(ctx context.Context, peer *nat.DesktopPeer) error {
						if err := peer.WriteControl(ctx, proto.CtrlPing, nil); err != nil {
							return err
						}
						m, err := peer.ReadControl(ctx)
						if err != nil || m.Type != proto.CtrlPong {
							return errors.New("missing admitted transport pong")
						}
						active <- peer
						if tc.name == "signed-in-password-return" {
							return callbackErr
						}
						<-ctx.Done()
						<-peer.Done() // stop/revoke must close the channel before callback returns
						return ctx.Err()
					}, loopbackICE)
			})
			v := f.incoming(t, ctx)
			if v.Viewer.ID != f.viewer.id || v.Receiver.ID != f.receiver.id || v.Access != tc.access || v.Admitted {
				t.Fatal("unexpected pending authorization")
			}
			wantMode := account.DesktopAsk
			if tc.method == "directory" {
				wantMode = account.DesktopTrusted // actually selected by local receiver
			}
			if v.Mode != wantMode || f.manifests.Load() != 0 || f.turnPosts.Load() != 0 {
				t.Fatal("unexpected trust / ICE before receiver decision")
			}
			if tc.method == "password" {
				pw, err := f.idKey.OpenIDPassword(v)
				if err != nil || pw != tc.password || strings.Contains(v.PasswordBox, tc.password) {
					t.Fatal("receiver failed to verify its sealed device credential")
				}
			}
			remote := f.answer(t, ctx, v)
			if err := remote.Grant(ctx, func(ctx context.Context) error {
				if tc.name == "guest-password-no-broker-admit" {
					return nil // adversarial fixture: transport grant alone must not authorize
				}
				grant, err := f.api.AdmitDesktopInvitation(ctx, f.receiver.token, v.ID)
				if err != nil || !samePair(v, grant) || !grant.Admitted {
					return errors.New("fixture receiver could not admit")
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			want := error(ErrRevoked)
			var local *nat.DesktopPeer
			if tc.name != "guest-password-no-broker-admit" {
				m, err := remote.ReadControl(ctx)
				if err != nil || m.Type != proto.CtrlPing {
					t.Fatalf("receiver missing admitted ping: %v", err)
				}
				if err := remote.WriteControl(ctx, proto.CtrlPong, nil); err != nil {
					t.Fatal(err)
				}
				local = await(t, ctx, active)
				switch tc.name {
				case "directory-stop":
					cancelDial()
					want = context.Canceled
				case "guest-consent-revoke":
					// Remove the guest lease but keep the remote peer alive. Broker
					// monitoring, not transport loss, must end the callback.
					if err := f.api.CloseGuestDesktopReceiver(ctx, f.receiver.token); err != nil {
						t.Fatal(err)
					}
				case "signed-in-password-return":
					want = callbackErr
				}
			}
			if got := await(t, ctx, done); !errors.Is(got, want) {
				t.Fatalf("result = %v; want %v", got, want)
			}
			if local != nil {
				select {
				case <-local.Done():
				default:
					t.Fatal("Run returned with a live admitted peer")
				}
			}
			if !slices.Equal(phases, []string{"waiting", "connecting"}) || f.manifests.Load() != 1 || f.turnPosts.Load() != 0 || len(active) != 0 {
				t.Fatal("unexpected callbacks or ICE request count")
			}
			if _, err := f.api.DesktopInvitation(ctx, f.viewer.token, v.ID); !errors.Is(err, account.ErrDesktopUnavailable) {
				t.Fatal("viewer left an invitation behind")
			}
		})
	}
}

func TestPendingDeniedStoppedWithdrawn(t *testing.T) {
	for _, action := range []string{"wrong-password", "decline-consent", "stop", "withdraw"} {
		t.Run(action, func(t *testing.T) {
			f := broker(t, "other", account.RuntimeICEConfig{CredentialTTLSeconds: 60})
			ctx, stop := context.WithTimeout(t.Context(), 8*time.Second)
			dialCtx, cancel := context.WithCancel(ctx)
			var workers sync.WaitGroup
			defer func() { cancel(); stop(); workers.Wait() }()
			var called atomic.Bool
			done := make(chan error, 1)
			waiting := make(chan string, 2)
			method, credential := "consent", ""
			if action == "wrong-password" {
				method, credential = "password", "wrong-fixture-password"
			}
			workers.Go(func() {
				done <- Run(dialCtx, f.api, f.viewer.token, f.viewer.id, f.receiver.id, method, credential,
					func(p string) { waiting <- p }, func(context.Context, *nat.DesktopPeer) error { called.Store(true); return nil })
			})
			if phase := await(t, ctx, waiting); phase != "waiting" {
				t.Fatalf("phase = %q", phase)
			}
			v := f.incoming(t, ctx)
			want := error(ErrDenied)
			switch action {
			case "wrong-password", "decline-consent":
				if method == "password" {
					pw, err := f.idKey.OpenIDPassword(v)
					if err != nil || pw == "correct-fixture-password" {
						t.Fatal("expected incorrect plaintext at the receiver only")
					}
				}
				if _, err := f.api.DecideDesktopInvitation(ctx, f.receiver.token, v.ID, false, nil); err != nil {
					t.Fatal(err)
				}
			case "stop":
				cancel()
				want = context.Canceled
			case "withdraw":
				if err := f.api.SetDesktopReceiver(ctx, f.receiver.token, account.DesktopOff); err != nil {
					t.Fatal(err)
				}
				want = ErrExpired
			}
			if got := await(t, ctx, done); !errors.Is(got, want) || called.Load() || f.manifests.Load() != 0 || f.turnPosts.Load() != 0 || len(waiting) != 0 {
				t.Fatalf("pending outcome = %v; want %v without a connection", got, want)
			}
			if _, err := f.api.DesktopInvitation(ctx, f.viewer.token, v.ID); !errors.Is(err, account.ErrDesktopUnavailable) {
				t.Fatal("pending/declined invitation was not canceled")
			}
		})
	}
}

func TestGuestCannotInitiateAndDirectoryIsNotManual(t *testing.T) {
	f := broker(t, "guest", account.RuntimeICEConfig{CredentialTTLSeconds: 60})
	never := func(context.Context, *nat.DesktopPeer) error { t.Fatal("not authorized"); return nil }
	for _, method := range []string{"consent", "directory", "password"} {
		pw := ""
		if method == "password" {
			pw = "fixture receiver secret"
		}
		err := Run(t.Context(), f.api, f.receiver.token, f.receiver.id, f.viewer.id, method, pw, nil, never)
		if !errors.Is(err, account.ErrSession) {
			t.Fatalf("guest initiation for %s = %v", method, err)
		}
	}
	err := Run(t.Context(), f.api, f.viewer.token, f.viewer.id, f.receiver.id, "directory", "", nil, never)
	if !errors.Is(err, account.ErrDesktopUnavailable) || f.manifests.Load() != 0 || f.turnPosts.Load() != 0 {
		t.Fatalf("directory reached a guest receiver: %v", err)
	}
}
