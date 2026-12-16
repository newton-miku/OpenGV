package mobileapi

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"testing"
	"time"

	"opengv/internal/desktopcore"
	"opengv/internal/mobilelive"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

// Exercise the actual adapter, not the login fixture. The transcript has no
// sockets, account, decoder, audio device or platform clipboard.
type clipTranscript struct {
	nat.DesktopLink
	reports chan nat.DesktopMessage
	video   chan []byte
	done    chan struct{}
}

func (p *clipTranscript) Done() <-chan struct{} { return p.done }
func (p *clipTranscript) Close()                { close(p.done) }

func (p *clipTranscript) ReadControl(ctx context.Context) (nat.DesktopMessage, error) {
	select {
	case m := <-p.reports:
		return m, nil
	case <-ctx.Done():
		return nat.DesktopMessage{}, ctx.Err()
	}
}

func (p *clipTranscript) WriteControl(_ context.Context, typ uint32, _ []byte) error {
	if typ == proto.CtrlKeyframe || typ == proto.CtrlSelectDisplay {
		return nil
	}
	return nat.ErrDesktopClosed // no clipboard write is expected in these tests
}

func (p *clipTranscript) ReadVideoFragment(ctx context.Context) ([]byte, error) {
	select {
	case b := <-p.video:
		return b, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (p *clipTranscript) ReadAudioPacket(ctx context.Context) ([]byte, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestClipboardStatusAndAttemptScope(t *testing.T) {
	p := &clipTranscript{reports: make(chan nat.DesktopMessage, 1), video: make(chan []byte, 1), done: make(chan struct{})}
	s, err := mobilelive.OpenWith(t.Context(), p, desktopcore.MediaSetup{
		Displays: []proto.DisplayDesc{{Primary: 1}},
		Server:   proto.ServerInfo{Width: 158, Height: 92, FPS: 30},
	})
	if err != nil {
		t.Fatal(err)
	}
	const id = 17
	c := &Client{attempt: &attempt{id: id, lan: true, state: "streaming", live: sessionAdapter{s}}}
	done := make(chan error, 1)
	go func() { done <- s.Run(t.Context()) }()
	defer func() {
		s.Close()
		deadline(t, done)
	}()

	check := func(attempt int64, available, enabled bool) {
		t.Helper()
		var status map[string]any
		if err := json.Unmarshal([]byte(c.ClipboardStatus(attempt)), &status); err != nil {
			t.Fatal(err)
		}
		if status["available"] != available || status["enabled"] != enabled || status["limit"] != float64(1<<20) {
			t.Fatalf("clipboard status for %d: %v", attempt, status)
		}
	}
	check(0, false, false)
	check(id, false, false)
	if c.SetClipboardSync(id, 1, true) || !c.SetClipboardSync(id, 0, false) {
		t.Fatal("pre-presentation opt-in or failure to opt out")
	}

	// Parameter-set and IDR headers only. No video decoding or rendering.
	au, err := hex.DecodeString("000000016742001e25a0a37ab400000168290e3c8000000165b2c0")
	if err != nil {
		t.Fatal(err)
	}
	p.video <- append((proto.VideoFragHdr{FrameID: 1, FragCount: 1, PayloadLen: uint16(len(au))}).Marshal(), au...)
	var frame *Frame
	until := time.Now().Add(time.Second)
	for frame == nil && time.Now().Before(until) {
		frame = c.NextFrame(id)
		if frame == nil {
			time.Sleep(time.Millisecond)
		}
	}
	if frame == nil || !c.Submitted(id, frame.Epoch(), frame.TimeUs()) || !c.Rendered(id, frame.Epoch(), frame.TimeUs()) {
		t.Fatal("scripted frame not acknowledged")
	}
	e := frame.Epoch()
	check(id, false, false)
	if c.SetClipboardSync(id, e, true) {
		t.Fatal("rendered without a LAN permission report")
	}
	p.reports <- nat.DesktopMessage{Type: proto.CtrlPeerInfo, Payload: proto.Blob([]byte("{}"))}
	until = time.Now().Add(time.Second)
	for !s.ClipboardSync().Available && time.Now().Before(until) {
		time.Sleep(time.Millisecond)
	}
	check(id, true, false)
	if c.SetClipboardSync(id, e+1, true) || !c.SetClipboardSync(id, e, true) ||
		c.SetClipboardSync(id+1, e, false) || c.SendClipboard(id+1, e, "foreign") || c.SendClipboard(id, e+1, "stale") {
		t.Fatal("attempt or epoch isolation failed")
	}
	check(id+1, false, false)
	check(id, true, true)
	var active clipView
	if err := json.Unmarshal([]byte(c.ClipboardStatus(id)), &active); err != nil || active.Epoch != e || active.Grant <= 0 {
		t.Fatal("missing clipboard epoch or grant")
	}
	p.reports <- nat.DesktopMessage{Type: proto.CtrlClipText, Payload: proto.Blob([]byte("synthetic"))}
	until = time.Now().Add(time.Second)
	for s.ClipboardSync().Pending == 0 && time.Now().Before(until) {
		time.Sleep(time.Millisecond)
	}
	if c.NextClipboardForGrant(id+1, e, active.Grant) != "" || c.NextClipboardForGrant(id, e, active.Grant+1) != "" ||
		c.NextClipboardForGrant(id, e, active.Grant) != "synthetic" || !c.SendClipboardForGrant(id, e, active.Grant, "synthetic") {
		t.Fatal("grant-bound dequeue or echo suppression failed")
	}
	if !c.SetClipboardSync(id, 0, false) || c.SendClipboard(id, e, "off") {
		t.Fatal("same-attempt opt-out required the current epoch")
	}
	check(id, true, false)
	if !c.SetClipboardSync(id, e, true) || c.SendClipboardForGrant(id, e, active.Grant, "delayed") {
		t.Fatal("re-enabled stream accepted an old listener")
	}
	check(id, true, true)
	s.RestrictClipboard()
	check(id, false, false)
	if c.SetClipboardSync(id, e, true) {
		t.Fatal("adapter overrode restricted scope")
	}
}

type slowClipboardClose struct {
	testStream
	revoked, closing, release chan struct{}
}

func (s *slowClipboardClose) RestrictClipboard() { close(s.revoked) }
func (s *slowClipboardClose) Close() {
	close(s.closing)
	<-s.release
}

func TestClipboardDisconnectDetachesBeforeCleanup(t *testing.T) {
	old := &slowClipboardClose{revoked: make(chan struct{}), closing: make(chan struct{}), release: make(chan struct{})}
	stopped := make(chan struct{})
	c := &Client{attempt: &attempt{id: 1, lan: true, state: "streaming", live: old, stop: func() { close(stopped) }}}
	returned := make(chan struct{})
	go func() { c.DisconnectAsync(1); close(returned) }()
	defer func() {
		close(old.release)
		deadline(t, stopped)
	}()
	deadline(t, returned)
	deadline(t, old.closing)
	select {
	case <-old.revoked:
	default:
		t.Fatal("cleanup began before local revocation")
	}
	if c.stream(1) != nil {
		t.Fatal("old attempt still published")
	}
	c.DisconnectAsync(1)
	select {
	case <-stopped:
		t.Fatal("repeated disconnect cancelled a graceful close")
	default:
	}
	fresh := &testStream{}
	c.mu.Lock()
	c.attempt = &attempt{id: 2, lan: true, state: "streaming", live: fresh}
	c.mu.Unlock()
	c.DisconnectAsync(1)
	if c.SendClipboardForGrant(1, 7, 1, "late") || c.NextClipboardForGrant(1, 7, 1) != "" ||
		c.SetClipboardSync(1, 0, false) || c.stream(2) != fresh || fresh.calls.Load() != 0 {
		t.Fatal("old listener or cleanup reached the replacement attempt")
	}
}

func TestClipboardAdapterUsesAccountLimit(t *testing.T) {
	p := &clipTranscript{reports: make(chan nat.DesktopMessage, 4), done: make(chan struct{})}
	p.reports <- nat.DesktopMessage{Type: proto.CtrlHostInfo, Payload: proto.Blob([]byte("test"))}
	p.reports <- nat.DesktopMessage{Type: proto.CtrlDisplayList, Payload: proto.DisplayList([]proto.DisplayDesc{{Primary: 1}})}
	p.reports <- nat.DesktopMessage{Type: proto.CtrlServerInfo, Payload: (proto.ServerInfo{Width: 158, Height: 92, FPS: 30}).Marshal()}
	p.reports <- nat.DesktopMessage{Type: proto.CtrlVideoCodecData, Payload: proto.Blob(nil)}
	s, err := mobilelive.Open(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if status := (sessionAdapter{s}).clipState(); status.Limit != proto.DesktopClipboardBytes || status.Available || status.Enabled {
		t.Fatalf("account adapter before presentation: %+v", status)
	}
}
