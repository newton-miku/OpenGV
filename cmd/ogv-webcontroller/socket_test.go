package main

import (
	"context"
	"encoding/json"
	"errors"
	"golang.org/x/net/websocket"
	"net/http/httptest"
	"opengv/internal/proto"
	"opengv/internal/webnative"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type frameFixture struct {
	key bool
	p   []byte
}
type recordingSession struct {
	closeOnce sync.Once
	closed    chan struct{}
	events    chan proto.InputEvent
	asks      chan struct{}
	frames    chan frameFixture
}

func newRecording() *recordingSession {
	return &recordingSession{closed: make(chan struct{}), events: make(chan proto.InputEvent, 20), asks: make(chan struct{}, 5), frames: make(chan frameFixture, 8)}
}
func (s *recordingSession) Info() webnative.Info {
	return webnative.Info{Peer: "local fixture", Width: 128, Height: 96, FPS: 30}
}
func (s *recordingSession) Input(v proto.InputEvent) error {
	select {
	case <-s.closed:
		return errors.New("ended")
	case s.events <- v:
		return nil
	}
}
func (s *recordingSession) RequestKeyframe() error {
	select {
	case s.asks <- struct{}{}:
	default:
	}
	return nil
}
func (s *recordingSession) Close() { s.closeOnce.Do(func() { close(s.closed) }) }
func (s *recordingSession) Pump(ctx context.Context, emit func(bool, []byte) error) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.closed:
			return nil
		case f := <-s.frames:
			if e := emit(f.key, f.p); e != nil {
				return e
			}
		}
	}
}

type socketRig struct {
	h                     *bridge
	server                *httptest.Server
	origin, wsURL, secret string
}

func newSocketRig(t *testing.T, dial dialFunc) *socketRig {
	t.Helper()
	server := httptest.NewUnstartedServer(nil)
	origin := "http://" + server.Listener.Addr().String()
	token := strings.Repeat("t", 43)
	h := newBridge(context.Background(), config{origin: origin, target: "127.0.0.1:47000"}, token, dial)
	server.Config.Handler = h
	server.Start()
	t.Cleanup(func() { h.stop(); server.Close() })
	return &socketRig{h, server, origin, "ws" + strings.TrimPrefix(origin, "http") + "/session", token}
}
func (x *socketRig) socket(t *testing.T, origin string) *websocket.Conn {
	t.Helper()
	ws, e := websocket.Dial(x.wsURL, "", origin)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = ws.Close() })
	return ws
}
func helloTest(token, target, pass string) map[string]any {
	return map[string]any{"type": "connect", "token": token, "host": target, "password": pass}
}
func sendObj(t *testing.T, ws *websocket.Conn, m map[string]any) {
	t.Helper()
	bytes, e := json.Marshal(m)
	if e != nil {
		t.Fatal(e)
	}
	sendText(t, ws, string(bytes))
}
func sendText(t *testing.T, ws *websocket.Conn, v string) {
	t.Helper()
	_ = ws.SetWriteDeadline(time.Now().Add(3 * time.Second))
	if e := websocket.Message.Send(ws, v); e != nil {
		t.Fatal(e)
	}
}
func expectState(t *testing.T, ws *websocket.Conn, want string) screenState {
	t.Helper()
	_ = ws.SetReadDeadline(time.Now().Add(3 * time.Second))
	var v string
	if e := websocket.Message.Receive(ws, &v); e != nil {
		t.Fatal(want, e)
	}
	var st screenState
	if json.Unmarshal([]byte(v), &st) != nil || st.Type != "state" || st.State != want {
		t.Fatalf("expected %s; got %q", want, st.State)
	}
	return st
}
func waitEvent(t *testing.T, s *recordingSession, kind int32, down int32) {
	t.Helper()
	select {
	case e := <-s.events:
		if int32(e.Type) != kind || e.P3 != down {
			t.Fatalf("wrong native event: %v", e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("native event missing")
	}
}
func nativeQuiet(t *testing.T, s *recordingSession) {
	t.Helper()
	select {
	case e := <-s.events:
		t.Fatalf("unexpected native input %v", e)
	case <-time.After(45 * time.Millisecond):
	}
}

func TestWebSocketAdmissionNeverDialsWrongOriginTokenTarget(t *testing.T) {
	var calls atomic.Int32
	r := newSocketRig(t, func(context.Context, string, string, func()) (nativeSession, error) {
		calls.Add(1)
		return nil, errors.New("not expected")
	})
	if ws, e := websocket.Dial(r.wsURL, "", "http://not-this-origin.invalid"); e == nil {
		_ = ws.Close()
		t.Fatal("wrong origin upgraded")
	}
	for _, entry := range []map[string]any{helloTest("another", r.h.cfg.target, "ephemeral"), helloTest(r.secret, "127.0.0.1:47001", "ephemeral"), helloTest(r.secret, r.h.cfg.target, "-"), helloTest(r.secret, r.h.cfg.target, ""), helloTest(r.secret, "https://example.invalid/", "ephemeral"), {"type": "connect", "token": r.secret, "host": r.h.cfg.target, "password": "ephemeral", "extra": true}} {
		ws := r.socket(t, r.origin)
		sendObj(t, ws, entry)
		expectState(t, ws, "error")
		_ = ws.Close()
	}
	if calls.Load() != 0 {
		t.Fatal("unexpected dial count", calls.Load())
	}
}
func TestWebSocketPendingCancelInterruptsDial(t *testing.T) {
	canceled := make(chan struct{})
	r := newSocketRig(t, func(ctx context.Context, host, password string, wait func()) (nativeSession, error) {
		wait()
		<-ctx.Done()
		close(canceled)
		return nil, ctx.Err()
	})
	ws := r.socket(t, r.origin)
	sendObj(t, ws, helloTest(r.secret, r.h.cfg.target, "ephemeral"))
	expectState(t, ws, "connecting")
	expectState(t, ws, "waiting")
	sendText(t, ws, `{"type":"disconnect"}`)
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("waiting dial did not cancel")
	}
}
func TestWebSocketApprovalFirstKeyArmAndRelease(t *testing.T) {
	gate := make(chan struct{})
	s := newRecording()
	r := newSocketRig(t, func(ctx context.Context, target, password string, wait func()) (nativeSession, error) {
		wait()
		select {
		case <-gate:
			return s, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	ws := r.socket(t, r.origin)
	sendObj(t, ws, helloTest(r.secret, r.h.cfg.target, "ephemeral"))
	expectState(t, ws, "connecting")
	expectState(t, ws, "waiting")
	const arm = `{"type":"input-mode","enabled":true}`
	const press = `{"type":"input","kind":"key","code":"KeyA","down":true}`
	const barrier = `{"type":"keyframe"}`
	sendText(t, ws, arm)
	sendText(t, ws, press)
	nativeQuiet(t, s)
	other := r.socket(t, r.origin)
	sendObj(t, other, helloTest(r.secret, r.h.cfg.target, "ephemeral"))
	expectState(t, other, "error")
	_ = other.Close()
	close(gate)
	st := expectState(t, ws, "connected")
	if st.Width != 128 || st.Height != 96 || st.FPS != 30 || st.Peer != "local fixture" {
		t.Fatal(st)
	}
	sendText(t, ws, arm)
	sendText(t, ws, press)
	sendText(t, ws, barrier)
	select {
	case <-s.asks:
	case <-time.After(2 * time.Second):
		t.Fatal("pre-frame command barrier")
	}
	nativeQuiet(t, s)
	s.frames <- frameFixture{false, []byte{1}}
	s.frames <- frameFixture{true, []byte{0, 0, 1, 0x65, 0x22}}
	var b []byte
	_ = ws.SetReadDeadline(time.Now().Add(2 * time.Second))
	if e := websocket.Message.Receive(ws, &b); e != nil || len(b) != 6 || b[0] != 1 || b[4] != 0x65 {
		t.Fatal("key frame not received", e, len(b))
	}
	sendText(t, ws, press)
	nativeQuiet(t, s)
	sendText(t, ws, arm)
	sendText(t, ws, press)
	waitEvent(t, s, int32(proto.InKey), 1)
	sendText(t, ws, press)
	nativeQuiet(t, s)
	sendText(t, ws, `{"type":"input-mode","enabled":false}`)
	waitEvent(t, s, int32(proto.InKey), 0)
	sendText(t, ws, press)
	nativeQuiet(t, s)
	sendText(t, ws, arm)
	sendText(t, ws, press)
	waitEvent(t, s, int32(proto.InKey), 1)
	sendText(t, ws, `{"type":"disconnect"}`)
	expectState(t, ws, "closed")
	waitEvent(t, s, int32(proto.InKey), 0)
	select {
	case <-s.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("native connection remained open")
	}
}
func TestOnlyExactTextCommands(t *testing.T) {
	for _, q := range []string{`[]`, `{"type":null}`, `{"type":"input","type":"input"}`, `{"type":"input"} []`, `{"abnormally-long-message-field-name":1}`} {
		if _, e := object([]byte(q)); e == nil {
			t.Fatal("unexpected", q)
		}
	}
	var b []byte
	for _, q := range []struct {
		p []byte
		t byte
	}{{[]byte("{}"), websocket.BinaryFrame}, {[]byte{0xff}, websocket.TextFrame}, {make([]byte, maxCommandBytes+1), websocket.TextFrame}} {
		if e := commandCodec.Unmarshal(q.p, q.t, &b); e == nil {
			t.Fatal("invalid payload accepted")
		}
	}
	var q bucket
	now := time.Now()
	for range 96 {
		if !q.allow(now) {
			t.Fatal("burst")
		}
	}
	if q.allow(now) || !q.allow(now.Add(time.Second)) {
		t.Fatal("rate cap")
	}
}
