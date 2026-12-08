package mobileapi

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"opengv/internal/account"
	"opengv/internal/mobiledial"
)

// This deterministic test double exercises only attempt dispatch, never media or transport correctness.
// The independent mobileinterop fixture exercises real datachannels and v1 control messages.
type testStream struct {
	started   chan struct{}
	closed    atomic.Bool
	presented atomic.Bool
	calls     atomic.Int32
}

func (s *testStream) Run(ctx context.Context) error { close(s.started); <-ctx.Done(); return ctx.Err() }
func (s *testStream) Close()                        { s.closed.Store(true) }
func (s *testStream) state() liveState {
	return liveState{epoch: 7, presented: s.presented.Load(), activeDisplay: 0, displays: []string{"本机显示器"}}
}
func (s *testStream) nextFrame() *Frame {
	if s.closed.Load() {
		return nil
	}
	return &Frame{epoch: 7, pts: 1, key: true, data: []byte{1}, sps: []byte{2}, pps: []byte{3}}
}
func (s *testStream) admissible(epoch int64) bool {
	s.calls.Add(1)
	return !s.closed.Load() && epoch == 7
}
func (s *testStream) Submitted(epoch, pts int64) bool                { return s.admissible(epoch) && pts == 1 }
func (s *testStream) Rendered(epoch, pts int64) bool                 { return s.admissible(epoch) && pts == 1 }
func (s *testStream) SetInput(epoch int64, _ bool) bool              { return s.admissible(epoch) }
func (s *testStream) Input(epoch int64, _ string, p1, p2 int64) bool { return s.admissible(epoch) }
func (s *testStream) SwitchDisplay(epoch int64, index int) bool {
	return s.admissible(epoch) && index == 1
}
func (s *testStream) RequestQuality(epoch int64, kbps, fps, color uint32) bool {
	return s.admissible(epoch) && kbps == 8000 && fps == 60 && color == 0
}

type dialRequest struct {
	ctx    context.Context
	ready  func(context.Context, liveStream) error
	answer chan liveStream
	done   chan struct{}
}

func deadline[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(4 * time.Second):
		t.Fatal("local fixture timed out")
		var zero T
		return zero
	}
}

func sessionJSON(t *testing.T, c *Client, id int64) snapshot {
	t.Helper()
	var s snapshot
	if err := json.Unmarshal([]byte(c.Status(id)), &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func logInFixture(t *testing.T, dial connector) *Client {
	t.Helper()
	a, _ := localAccount(t, nil)
	c := makeClient(a, dial)
	t.Cleanup(c.Close)
	if _, err := c.Login("alice", fixturePass, account.NewSecret(), "Android fixture"); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestAttemptIsolationBeforeGrantAndAcrossReuse(t *testing.T) {
	requests := make(chan dialRequest, 3)
	c := logInFixture(t, func(ctx context.Context, _ *account.Client, token, self, target, method, password string, phase func(string), ready func(context.Context, liveStream) error) error {
		q := dialRequest{ctx, ready, make(chan liveStream, 1), make(chan struct{})}
		defer close(q.done)
		requests <- q
		phase("waiting")
		select {
		case l := <-q.answer:
			return ready(ctx, l)
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	start := func() (int64, dialRequest) {
		id, err := c.Connect("987654321", "consent", "")
		if err != nil {
			t.Fatal(err)
		}
		return id, deadline(t, requests)
	}
	a, first := start()
	if s := sessionJSON(t, c, a); s.State != "connecting" || s.Presented || s.InputEnabled || c.NextFrame(a) != nil || c.Input(a, 7, "key", 65, 1) {
		t.Fatal("unauthorized attempt looked active")
	}
	if _, err := c.Connect("876543210", "directory", ""); err == nil {
		t.Fatal("overlapping connection allowed")
	}
	c.Disconnect(a)
	deadline(t, first.done)
	b, second := start()
	if b <= a {
		t.Fatal("attempt id reused")
	}
	late := &testStream{started: make(chan struct{})}
	if err := first.ready(context.Background(), late); !errors.Is(err, context.Canceled) || !late.closed.Load() {
		t.Fatal("late grant attached to replacement attempt")
	}
	live := &testStream{started: make(chan struct{})}
	second.answer <- live
	deadline(t, live.started)
	if s := sessionJSON(t, c, b); s.State != "streaming" || s.Epoch != 7 || s.Presented || s.InputEnabled || len(s.Displays) != 1 {
		t.Fatal("transport admitted but status misrepresented presentation")
	}
	if c.Submitted(a, 7, 1) || c.Rendered(a, 7, 1) || c.SetInput(a, 7, true) || c.Input(a, 7, "key", 65, 1) || c.SwitchDisplay(a, 7, 1) || c.NextFrame(a) != nil || live.calls.Load() != 0 {
		t.Fatal("stale attempt reached newly admitted media")
	}
	if c.Submitted(b, 6, 1) || !c.Submitted(b, 7, 1) || c.SwitchDisplay(b, 7, 1<<34) {
		t.Fatal("epoch/index guard lost")
	}
	live.presented.Store(true)
	if s := sessionJSON(t, c, b); !s.Presented || s.Message != "当前屏幕已呈现" {
		t.Fatal("rendered screen reported as still pending")
	}
	live.presented.Store(false)
	if s := sessionJSON(t, c, b); s.Presented || !strings.Contains(s.Message, "等待") {
		t.Fatal("new decoder epoch reported as visible")
	}
	f := c.NextFrame(b)
	if f == nil || !f.Key() || f.TimeUs() != 1 || f.Epoch() != 7 {
		t.Fatal("current frame getter mismatch")
	}
	buf := f.Data()
	buf[0] = 90
	if f.Data()[0] != 1 {
		t.Fatal("caller mutated frame")
	}
	c.Disconnect(a)
	if live.closed.Load() {
		t.Fatal("old disconnect tore down current grant")
	}
	c.Disconnect(b)
	deadline(t, second.done)
	if !live.closed.Load() || c.Rendered(b, 7, 1) || c.SetInput(b, 7, true) || sessionJSON(t, c, b).State != "closed" {
		t.Fatal("ended stream still holds authority")
	}
}

func TestConnectDevicePasswordBounds(t *testing.T) {
	// Exercise the synchronous JNI-facing admission check, not ICE or the receiver.
	seen := make(chan string, 16)
	c := logInFixture(t, func(_ context.Context, _ *account.Client, _, _, _, _, pass string, _ func(string), _ func(context.Context, liveStream) error) error {
		seen <- pass
		return mobiledial.ErrDenied
	})
	target := "987654321"
	if target == c.user.self {
		target = "987654322"
	}
	for _, pass := range []string{"", strings.Repeat("x", 129), strings.Repeat("é", 65), "a\nb", "x\u0085y", string([]byte{0xff})} {
		if attempt, err := c.Connect(target, "password", pass); attempt != 0 || err == nil {
			t.Fatal("invalid device credential started an attempt")
		}
	}
	for _, pass := range []string{"7", strings.Repeat("a", 128), strings.Repeat("é", 64)} {
		id, err := c.Connect(target, "password", pass)
		if err != nil || id <= 0 || deadline(t, seen) != pass {
			t.Fatal("valid device credential was rejected or changed")
		}
		c.Disconnect(id)
	}
}

func TestUIFailureMessagesNeverEchoSecrets(t *testing.T) {
	const untrusted = "credential-body-must-not-be-reflected"
	for _, err := range []error{errors.New(untrusted), errors.Join(mobiledial.ErrDenied, errors.New(untrusted)), errors.Join(account.ErrBusy, errors.New(untrusted))} {
		if got := failureMessage(err); got == "" || strings.Contains(got, untrusted) {
			t.Fatalf("unredacted reason: %q", got)
		}
	}
	zero := new(Frame)
	if zero.Key() || zero.Epoch() != 0 || zero.TimeUs() != 0 || zero.Width() != 0 || zero.Height() != 0 || zero.Data() != nil || zero.SPS() != nil || zero.PPS() != nil {
		t.Fatal("empty bound frame was not safe")
	}
}
