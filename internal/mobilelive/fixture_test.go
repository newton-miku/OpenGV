package mobilelive

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"sync"
	"testing"
	"time"

	"opengv/internal/nat"
	"opengv/internal/proto"
)

// In-process, grant-preconditioned protocol transcript for deterministic
// state/ordering tests. No network, credentials, injector or decoder.
type scriptLink struct {
	control, sent chan nat.DesktopMessage
	video, audio  chan []byte
	done          chan struct{}
	end           sync.Once
}

func newScript() *scriptLink {
	return &scriptLink{make(chan nat.DesktopMessage, 128), make(chan nat.DesktopMessage, 128),
		make(chan []byte, 128), make(chan []byte), make(chan struct{}), sync.Once{}}
}

func scriptRead[T any](ctx context.Context, done <-chan struct{}, queue <-chan T) (T, error) {
	var zero T
	select {
	case v := <-queue:
		return v, nil
	case <-ctx.Done():
		return zero, ctx.Err()
	case <-done:
		return zero, nat.ErrDesktopClosed
	}
}

func (l *scriptLink) ReadControl(ctx context.Context) (nat.DesktopMessage, error) {
	return scriptRead(ctx, l.done, l.control)
}
func (l *scriptLink) WriteControl(ctx context.Context, typ uint32, body []byte) error {
	select {
	case l.sent <- nat.DesktopMessage{Type: typ, Payload: bytes.Clone(body)}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-l.done:
		return nat.ErrDesktopClosed
	}
}
func (l *scriptLink) ReadVideoFragment(ctx context.Context) ([]byte, error) {
	return scriptRead(ctx, l.done, l.video)
}
func (l *scriptLink) ReadAudioPacket(ctx context.Context) ([]byte, error) {
	return scriptRead(ctx, l.done, l.audio)
}
func (l *scriptLink) WriteAudioPacket(context.Context, []byte) error {
	return errors.New("unexpected controller audio write")
}
func (l *scriptLink) WriteVideoFrame(context.Context, uint16, []byte) error {
	return errors.New("unexpected controller video write")
}
func (l *scriptLink) Route() (nat.ProbeResult, error) {
	return nat.ProbeResult{}, errors.New("script has no network route")
}
func (l *scriptLink) DirectOnly() bool                       { return true }
func (l *scriptLink) LocalCandidates() nat.LocalCandidateSet { return nat.LocalCandidateSet{} }
func (l *scriptLink) Done() <-chan struct{}                  { return l.done }
func (l *scriptLink) Close()                                 { l.end.Do(func() { close(l.done) }) }

// Shared desktopcore header vectors; they exercise admission/gating, not pixel decoding.
func header(s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return b
}

var (
	sps = header("000000016742001e25a0a37ab4") // cropped 158x92, SPS id 3
	pps = header("00000168290e3c80")           // PPS id 4 names SPS 3
	idr = header("00000165b2c0")
	dep = header("00000141cb")
)

func join(parts ...[]byte) []byte { return bytes.Join(parts, nil) }

func (l *scriptLink) host(typ uint32, body []byte) {
	l.control <- nat.DesktopMessage{Type: typ, Payload: body}
}

func (l *scriptLink) expect(t *testing.T, typ uint32) []byte {
	t.Helper()
	ctx, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	for {
		m, err := scriptRead(ctx, ctx.Done(), l.sent)
		if err != nil {
			t.Fatalf("controller did not send %d: %v", typ, err)
		}
		if m.Type == typ {
			return m.Payload
		}
		if m.Type != proto.CtrlKeyframe {
			t.Fatalf("unexpected controller message %d, wanted %d", m.Type, typ)
		}
	}
}

func (l *scriptLink) event(t *testing.T, want proto.InputEvent) {
	t.Helper()
	e, err := proto.ParseInputEvent(l.expect(t, proto.CtrlInputEvent))
	if err != nil || e != want {
		t.Fatalf("event = %+v, %v; want %+v", e, err, want)
	}
}

func openScript(t *testing.T, cfg []byte) (*Session, *scriptLink) {
	t.Helper()
	return openWith(t, context.Background(), cfg)
}

func openWith(t *testing.T, ctx context.Context, cfg []byte) (*Session, *scriptLink) {
	t.Helper()
	l := newScript()
	l.host(proto.CtrlHostInfo, proto.Blob([]byte("script")))
	l.host(proto.CtrlDisplayList, proto.DisplayList([]proto.DisplayDesc{{Name: "aux"}, {Name: "ma\nin", Primary: 1}}))
	l.host(proto.CtrlServerInfo, (proto.ServerInfo{Width: 158, Height: 92, FPS: 30}).Marshal())
	l.host(proto.CtrlVideoCodecData, proto.Blob(cfg))
	s, err := Open(ctx, l)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	if b := l.expect(t, proto.CtrlSelectDisplay); len(b) != 4 || binary.LittleEndian.Uint32(b) != 1 {
		t.Fatal("wrong primary display selected")
	}
	return s, l
}

func wireFrame(id uint16, n, parts int, data []byte) []byte {
	h := proto.VideoFragHdr{FrameID: id, FragIdx: uint16(n), FragCount: uint16(parts), PayloadLen: uint16(len(data))}
	return append(h.Marshal(), data...)
}

func waitFor(t *testing.T, check func() bool) {
	t.Helper()
	deadline := time.NewTimer(time.Second)
	tick := time.NewTicker(time.Millisecond)
	defer deadline.Stop()
	defer tick.Stop()
	for !check() {
		select {
		case <-deadline.C:
			t.Fatal("timed out waiting for scripted host event")
		case <-tick.C:
		}
	}
}

func confirm(t *testing.T, s *Session, f *Frame) {
	t.Helper()
	if f == nil || !s.Submitted(f.Epoch, f.TimeUs) || !s.Rendered(f.Epoch, f.TimeUs) {
		t.Fatal("frame lacked a matching issued/submitted/rendered PTS")
	}
}
