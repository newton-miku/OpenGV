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
	"opengv/internal/proto"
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
	return liveState{epoch: 7, videoRates: true, captureFPS10: 599, encodeFPS10: 300, presented: s.presented.Load(), activeDisplay: 0, displays: []string{"本机显示器"}}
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
func (s *testStream) RejectFrame(epoch, pts int64) bool              { return s.admissible(epoch) && pts == 1 }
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
func (s *testStream) SendText(epoch int64, text string) bool {
	return s.admissible(epoch) && text != ""
}
func (s *testStream) audioState() audioView {
	return audioView{Enabled: true, Ready: true, Rate: 48000, Channels: 2, Blocks: 5, Dropped: 2, Queued: 1}
}
func (s *testStream) clipState() clipView {
	return clipView{Enabled: true, Pending: 1, Sent: 2, Received: 3, Rejected: 1, Limit: 1 << 20}
}
func (s *testStream) setAudio(epoch int64, on bool) bool     { return s.admissible(epoch) && on }
func (s *testStream) muteAudio(epoch int64, muted bool) bool { return s.admissible(epoch) && muted }
func (s *testStream) nextAudio() []byte {
	if s.closed.Load() {
		return nil
	}
	return []byte{1, 0, 2, 0}
}
func (s *testStream) setClipboard(epoch int64, on bool) bool { return s.admissible(epoch) && on }
func (s *testStream) nextClipboard() string {
	if s.closed.Load() {
		return ""
	}
	return "对端复制的文本"
}
func (s *testStream) sendClipboard(epoch int64, text string) bool {
	return s.admissible(epoch) && text != ""
}
func (s *testStream) RestrictClipboard() {}
func (s *testStream) NextClipboardForGrant(epoch, grant int64) string {
	if grant != 1 || !s.admissible(epoch) {
		return ""
	}
	return s.nextClipboard()
}
func (s *testStream) SendClipboardForGrant(epoch, grant int64, text string) bool {
	return grant == 1 && s.sendClipboard(epoch, text)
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
	if s := sessionJSON(t, c, b); s.State != "streaming" || s.Epoch != 7 || s.VideoRatesV1 || s.Presented || s.InputEnabled || len(s.Displays) != 1 {
		t.Fatal("transport admitted but status misrepresented presentation")
	}
	if c.RejectFrame(a, 7, 1) || c.Submitted(a, 7, 1) || c.Rendered(a, 7, 1) || c.SetInput(a, 7, true) || c.Input(a, 7, "key", 65, 1) || c.SwitchDisplay(a, 7, 1) || c.NextFrame(a) != nil || live.calls.Load() != 0 {
		t.Fatal("stale attempt reached newly admitted media")
	}
	if c.RejectFrame(b, 6, 1) || !c.RejectFrame(b, 7, 1) || c.Submitted(b, 6, 1) || !c.Submitted(b, 7, 1) || c.SwitchDisplay(b, 7, 1<<34) {
		t.Fatal("epoch/index guard lost")
	}
	live.presented.Store(true)
	if s := sessionJSON(t, c, b); !s.Presented || !s.TextInputV1 || !s.VideoRatesV1 || s.CaptureFPS10 != 599 || s.EncodeFPS10 != 300 || s.Message != "当前屏幕已呈现" {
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
	if !live.closed.Load() || c.RejectFrame(b, 7, 1) || c.Rendered(b, 7, 1) || c.SetInput(b, 7, true) || sessionJSON(t, c, b).State != "closed" {
		t.Fatal("ended stream still holds authority")
	}
}

// Text is control input, so it follows the keyboard grant, the attempt id and the
// epoch rules; an oversized or invalid payload is refused before the stream.
func TestSendTextFollowsTheKeyboardGrant(t *testing.T) {
	live := &testStream{started: make(chan struct{})}
	c := logInFixture(t, func(ctx context.Context, _ *account.Client, _, _, _, _, _ string, _ func(string), ready func(context.Context, liveStream) error) error {
		return ready(ctx, live)
	})
	if c.SendText(0, 0, "hi") {
		t.Fatal("unknown attempt typed text")
	}
	target := "987654321"
	if target == c.user.self {
		target = "987654322"
	}
	id, err := c.Connect(target, "consent", "")
	if err != nil || id <= 0 {
		t.Fatalf("grant failed: %v", err)
	}
	deadline(t, live.started)
	if c.SendText(id, 6, "hi") || c.SendText(id+1, 7, "hi") {
		t.Fatal("stale or foreign attempt typed text")
	}
	if c.SendText(id, 7, strings.Repeat("a", proto.MaxTextInputBytes+1)) || c.SendText(id, 7, string([]byte{0xff})) {
		t.Fatal("invalid payload reached the stream")
	}
	if !c.SendText(id, 7, "中文🙂") {
		t.Fatal("current grant refused text")
	}
	c.Disconnect(id)
	if c.SendText(id, 7, "hi") {
		t.Fatal("ended attempt typed text")
	}
}

// Audio and clipboard are local surfaces: nothing may reach them without a
// presented grant for this attempt, and both must fall silent afterwards.
func TestAudioAndClipboardSurfaceNeedsTheCurrentGrant(t *testing.T) {
	var idle audioView
	var idleClip clipView
	live := &testStream{started: make(chan struct{})}
	c := logInFixture(t, func(ctx context.Context, _ *account.Client, _, _, _, _, _ string, _ func(string), ready func(context.Context, liveStream) error) error {
		return ready(ctx, live)
	})
	// Nothing is playable before a grant, even for an unknown attempt id.
	if err := json.Unmarshal([]byte(c.AudioStatus(0)), &idle); err != nil {
		t.Fatal(err)
	}
	if idle.Enabled || idle.Ready || idle.Muted || idle.Rate != 48000 || idle.Channels != 2 {
		t.Fatalf("idle audio claimed a track: %+v", idle)
	}
	if err := json.Unmarshal([]byte(c.ClipboardStatus(0)), &idleClip); err != nil {
		t.Fatal(err)
	}
	if idleClip.Enabled || idleClip.Limit != 1<<20 {
		t.Fatalf("idle clipboard claimed consent: %+v", idleClip)
	}
	if c.NextAudioPCM(0) != nil || c.NextClipboard(0) != "" || c.SetAudio(0, 0, true) || c.SetAudioMuted(0, 0, true) ||
		c.SetClipboardSync(0, 0, true) || c.SendClipboard(0, 0, "x") {
		t.Fatal("unknown attempt reached a local surface")
	}
	target := "987654321"
	if target == c.user.self {
		target = "987654322"
	}
	id, err := c.Connect(target, "consent", "")
	if err != nil || id <= 0 {
		t.Fatalf("grant failed: %v", err)
	}
	deadline(t, live.started)
	if c.SetAudio(id, 6, true) || c.SetAudioMuted(id, 6, true) || c.SetClipboardSync(id, 6, true) || c.SendClipboard(id, 6, "x") {
		t.Fatal("stale epoch reached a local surface")
	}
	if c.SetAudio(id+1, 7, true) || c.SendClipboard(id+1, 7, "x") {
		t.Fatal("foreign attempt reached a local surface")
	}
	if !c.SetAudio(id, 7, true) || !c.SetAudioMuted(id, 7, true) {
		t.Fatal("current grant refused audio control")
	}
	if pcm := c.NextAudioPCM(id); len(pcm) != 4 {
		t.Fatalf("pcm block was %d bytes", len(pcm))
	}
	var a audioView
	if err := json.Unmarshal([]byte(c.AudioStatus(id)), &a); err != nil {
		t.Fatal(err)
	}
	if !a.Enabled || !a.Ready || a.Blocks != 5 || a.Dropped != 2 || a.Rate != 48000 || a.Channels != 2 {
		t.Fatalf("audio snapshot %+v", a)
	}
	if !c.SetClipboardSync(id, 7, true) {
		t.Fatal("clipboard consent was refused")
	}
	if got := c.NextClipboard(id); got != "对端复制的文本" {
		t.Fatalf("clipboard text %q", got)
	}
	if !c.SendClipboard(id, 7, "本机复制") || c.SendClipboard(id, 7, "") {
		t.Fatal("clipboard send gate was wrong")
	}
	var cl clipView
	if err := json.Unmarshal([]byte(c.ClipboardStatus(id)), &cl); err != nil {
		t.Fatal(err)
	}
	if !cl.Enabled || cl.Pending != 1 || cl.Received != 3 || cl.Limit != 1<<20 {
		t.Fatalf("clipboard snapshot %+v", cl)
	}
	c.Disconnect(id)
	if c.NextAudioPCM(id) != nil || c.NextClipboard(id) != "" || c.SetAudio(id, 7, true) || c.SetClipboardSync(id, 7, true) {
		t.Fatal("ended attempt kept a local surface alive")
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

// A failed attempt must explain itself: the stage it died at, a stable reason code and
// the device it was for. The UI decides between "retry now" and "authorize again" from
// the code, so a revoked grant is never retried silently and a transport blip is not
// presented as final.
func TestFailedAttemptCarriesItsReasonAndStage(t *testing.T) {
	for _, tc := range []struct {
		name, phase, reason string
		fail                error
	}{
		{"revoked", "waiting", "revoked", mobiledial.ErrRevoked},
		{"transient", "connecting", "network", mobiledial.ErrICE},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := logInFixture(t, func(ctx context.Context, _ *account.Client, _, _, target, method, _ string, phase func(string), _ func(context.Context, liveStream) error) error {
				if target != "987654321" || method != "consent" {
					t.Errorf("connector saw %q/%q", target, method)
				}
				phase(tc.phase)
				return tc.fail
			})
			id, err := c.Connect("987654321", "consent", "")
			if err != nil {
				t.Fatal(err)
			}
			var s snapshot
			for i := 0; i < 400; i++ {
				if s = sessionJSON(t, c, id); s.State == "failed" {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
			if s.State != "failed" || s.Reason != tc.reason || s.Phase != tc.phase {
				t.Fatalf("failure status lost its reason: %+v", s)
			}
			if s.Target != "987654321" || s.Method != "consent" || s.Message == "" {
				t.Fatalf("failure status lost its target or copy: %+v", s)
			}
			if strings.Contains(s.Message, "consent") {
				t.Fatalf("failure copy echoed the method: %q", s.Message)
			}
		})
	}
}

// Progress is observable to the end: once the grant attaches the stage is the media
// stream itself, so a UI can say "handshaking" and then stop saying anything else.
func TestPhaseReachesMediaWhenGrantAttaches(t *testing.T) {
	live := &testStream{started: make(chan struct{})}
	c := logInFixture(t, func(ctx context.Context, _ *account.Client, _, _, _, _, _ string, phase func(string), ready func(context.Context, liveStream) error) error {
		phase("waiting")
		phase("connecting")
		return ready(ctx, live)
	})
	id, err := c.Connect("987654321", "consent", "")
	if err != nil {
		t.Fatal(err)
	}
	deadline(t, live.started)
	if s := sessionJSON(t, c, id); s.State != "streaming" || s.Phase != "media" || s.Reason != "" {
		t.Fatalf("admitted attempt reported %q/%q", s.State, s.Phase)
	}
	c.Disconnect(id)
	if s := sessionJSON(t, c, id); s.State != "closed" {
		t.Fatalf("closed attempt reported %q", s.State)
	}
}
