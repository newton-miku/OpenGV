package main

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"opengv/internal/hostedinvite"
	"opengv/internal/proto"
	"opengv/internal/webnative"
)

// In-memory only: no OS desktop, listeners, input injection or media device.
type fixtureInviteMedia struct{ closes atomic.Int32 }

func (m *fixtureInviteMedia) Close()                                             { m.closes.Add(1) }
func (*fixtureInviteMedia) Info() webnative.Info                                 { return webnative.Info{} }
func (*fixtureInviteMedia) Pump(context.Context, func(bool, []byte) error) error { return nil }
func (*fixtureInviteMedia) Input(proto.InputEvent) error                         { return nil }
func (*fixtureInviteMedia) RequestKeyframe() error                               { return nil }

type fixtureInviteHost struct {
	addr, pw string
	answer   func(bool) bool
	busy     bool
	closes   atomic.Int32
	sealed   atomic.Bool
}

func (h *fixtureInviteHost) AssistanceAddress() string { return h.addr }
func (h *fixtureInviteHost) Password() string          { return h.pw }
func (h *fixtureInviteHost) decision() func(bool) bool { return h.answer }
func (h *fixtureInviteHost) roleBusy() bool            { return h.busy }
func (h *fixtureInviteHost) Close()                    { h.closes.Add(1) }
func (h *fixtureInviteHost) seal()                     { h.sealed.Store(true) }

func TestWebInviteNativeRequiresScopedManualDecision(t *testing.T) {
	for _, tc := range []struct {
		name                         string
		wait, ask, answer, valid, ok bool
		busy                         bool
	}{
		{name: "reject automatic native acceptance"},
		{name: "reject wait without concrete consent", wait: true, valid: true},
		{name: "reject unrecorded consent", wait: true, ask: true, answer: true},
		{name: "explicit denial", wait: true, ask: true, valid: true},
		{name: "real approved fixture", wait: true, ask: true, answer: true, valid: true, ok: true},
		{name: "role gate after approval", wait: true, ask: true, answer: true, valid: true, busy: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &fixtureInviteHost{addr: "127.0.0.1:12345", pw: "fixture-private", busy: tc.busy}
			var waits, decisions int
			h.answer = func(bool) bool { decisions++; return tc.valid }
			native := new(fixtureInviteMedia)
			var stale func(bool) bool
			m, err := acquireWebInviteLocal(context.Background(), func() { waits++ }, func(f func(bool) bool) {
				stale = f
				if tc.ask && f(tc.answer) != tc.valid {
					t.Fatal("did not record the exact synthetic native decision")
				}
			}, func() (webInviteNativeHost, error) { return h, nil }, func(ctx context.Context, addr, pw string, wait func()) (hostedinvite.Media, error) {
				if addr != h.addr || pw != h.pw {
					t.Fatal("did not use local ephemeral parameters")
				}
				if tc.wait {
					wait()
				}
				if tc.busy {
					return nil, errors.New("synthetic session conflict")
				}
				return native, nil // deliberately permissive fake transport
			})
			if (err == nil) != tc.ok || (m != nil) != tc.ok || h.sealed.Load() != tc.ok || (waits == 1) != tc.wait || (decisions == 1) != tc.ask {
				t.Fatal("native gate or seal is not strictly after manual consent")
			}
			if tc.busy && !errors.Is(err, errWebNativeBusy) {
				t.Fatal("role conflict was not distinguished from owner denial")
			}
			if tc.ok {
				if h.closes.Load() != 0 || native.closes.Load() != 0 {
					t.Fatal("listener dropped before media teardown")
				}
				var g sync.WaitGroup
				for range 8 {
					g.Go(m.Close)
				}
				g.Wait()
			}
			if h.closes.Load() != 1 || (!tc.busy && native.closes.Load() != 1) || (stale != nil && stale(true)) {
				t.Fatal("leaked resource, duplicate close or reusable stale decision")
			}
		})
	}
}

func TestWebInviteNativeLiteralLoopbackAndCancellation(t *testing.T) {
	for _, addr := range []string{"127.0.0.2:49180", "localhost:49180", "127.0.0.1", "127.0.0.1:0", "192.0.2.1:49180", "[::1]:49180"} {
		h := &fixtureInviteHost{addr: addr, pw: "fixture"}
		m, err := acquireWebInviteLocal(context.Background(), nil, nil, func() (webInviteNativeHost, error) { return h, nil }, func(context.Context, string, string, func()) (hostedinvite.Media, error) {
			panic("must not dial a non-literal-loopback target")
		})
		if m != nil || !errors.Is(err, errWebNativeDown) || h.closes.Load() != 1 {
			t.Fatal("invalid endpoint not rejected/closed")
		}
	}
	for _, pw := range []string{"", "-"} {
		h := &fixtureInviteHost{addr: "127.0.0.1:49180", pw: pw}
		_, err := acquireWebInviteLocal(context.Background(), nil, nil, func() (webInviteNativeHost, error) { return h, nil }, nil)
		if !errors.Is(err, errWebNativeDown) || h.closes.Load() != 1 {
			t.Fatal("empty/auto credential was accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m, err := acquireWebInviteLocal(ctx, nil, nil, nil, nil)
	if m != nil || !errors.Is(err, context.Canceled) {
		t.Fatal("an already revoked round must never start a listener")
	}
}

func TestWebInviteNativeCancelRevokesUnansweredRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	h := &fixtureInviteHost{addr: "127.0.0.1:49180", pw: "fixture", answer: func(bool) bool { t.Fatal("a revoked request was answered"); return false }}
	var stale func(bool) bool
	m, err := acquireWebInviteLocal(ctx, func() {}, func(f func(bool) bool) { stale = f; cancel() }, func() (webInviteNativeHost, error) { return h, nil }, func(admit context.Context, _, _ string, wait func()) (hostedinvite.Media, error) {
		wait()
		<-admit.Done()
		return nil, admit.Err()
	})
	if m != nil || !errors.Is(err, context.Canceled) || h.closes.Load() != 1 || stale == nil || stale(true) {
		t.Fatal("cancel did not join local host and revoke approval")
	}
}
