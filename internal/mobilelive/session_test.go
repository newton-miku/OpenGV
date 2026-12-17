package mobilelive

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"opengv/internal/desktopcore"
	"opengv/internal/proto"
)

func TestRunFragmentedMediaAndDeterministicHeldClose(t *testing.T) {
	s, l := openScript(t, join(sps, pps))
	st := s.State()
	if st.Epoch <= 0 || st.Presented || st.InputEnabled || st.SwitchSupported || st.ActiveDisplay != 1 || len(st.Displays) != 2 || st.Displays[1] != "显示屏 2（main）" {
		t.Fatalf("wrong initial state: %+v", st)
	}
	st.Displays[1] = "caller mutation"
	if s.State().Displays[1] == st.Displays[1] || s.SetInput(st.Epoch, true) || s.Input(st.Epoch, "move", 1, 2) {
		t.Fatal("state leaked ownership or enabled input before presentation")
	}
	run := make(chan error, 1)
	go func() { run <- s.Run(context.Background()) }()
	select {
	case l.audio <- []byte{1, 2, 3}: // mandatory read lane; no audio output assertion
	case <-time.After(time.Second):
		t.Fatal("audio lane not drained")
	}
	part := len(idr) / 2
	l.video <- wireFrame(65535, 1, 2, idr[part:])
	l.video <- wireFrame(65535, 0, 2, idr[:part])
	l.video <- wireFrame(0, 0, 1, dep)
	var first *Frame
	waitFor(t, func() bool { first = s.NextFrame(); return first != nil })
	if !first.Key || first.Width != 158 || first.Height != 92 || !bytes.Equal(first.Data, idr) || !bytes.Equal(first.SPS, sps) || !bytes.Equal(first.PPS, append([]byte{0}, pps...)) {
		t.Fatalf("wrong AVC/config: %+v", first)
	}
	if s.NextFrame() != nil || s.Rendered(first.Epoch, first.TimeUs) || s.Submitted(first.Epoch+1, first.TimeUs) || s.Submitted(first.Epoch, first.TimeUs+1) {
		t.Fatal("accepted fabricated receipt or allowed unchecked dropped reference")
	}
	if !s.Submitted(first.Epoch, first.TimeUs) || s.State().Presented || s.SetInput(first.Epoch, true) || !s.Rendered(first.Epoch, first.TimeUs) || s.Rendered(first.Epoch, first.TimeUs) {
		t.Fatal("incorrect submission/presentation boundary")
	}
	var delta *Frame
	waitFor(t, func() bool { delta = s.NextFrame(); return delta != nil })
	if delta.Key || delta.TimeUs <= first.TimeUs || len(delta.SPS)+len(delta.PPS) != 0 {
		t.Fatal("invalid dependent AU or MediaCodec PTS")
	}
	if s.Input(first.Epoch, "move", 0, 65535) || !s.SetInput(first.Epoch, true) {
		t.Fatal("input did not require explicit view-only opt-in")
	}
	if !s.Input(first.Epoch, "move", 0, 65535) || !s.Input(first.Epoch, "wheel", -120, 0) ||
		!s.Input(first.Epoch, "key", 0x41, 1) || !s.Input(first.Epoch, "button", 2, 1) || s.Input(first.Epoch, "key", 0x41, 1) {
		t.Fatal("input encoding, range or held-key tracking failed")
	}
	l.event(t, proto.InputEvent{Type: proto.InMouseAbs, P2: 65535})
	l.event(t, proto.InputEvent{Type: proto.InMouseWheel, P1: -120})
	l.event(t, proto.InputEvent{Type: proto.InKey, P1: 0x41, P3: 1})
	l.event(t, proto.InputEvent{Type: proto.InMouseBtn, P1: 2, P2: 1})
	closed := make(chan struct{})
	go func() { s.Close(); close(closed) }()
	l.event(t, proto.InputEvent{Type: proto.InMouseBtn, P1: 2})
	l.event(t, proto.InputEvent{Type: proto.InKey, P1: 0x41})
	l.expect(t, proto.CtrlPing)
	if s.Input(first.Epoch, "key", 0x41, 1) || s.Submitted(delta.Epoch, delta.TimeUs) || s.State().Presented {
		t.Fatal("close retained stale input or frame authority")
	}
	l.host(proto.CtrlPong, nil)
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("graceful Close did not return")
	}
	select {
	case err := <-run:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("run after local close: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Run did not join link workers")
	}
	s.Close()
}

func TestMiddleButtonReleaseOnInputDisable(t *testing.T) {
	s, l := openScript(t, nil)
	feed(t, s, 1, join(sps, pps, idr))
	f := issued(t, s)
	confirm(t, s, f)
	if !s.SetInput(f.Epoch, true) {
		t.Fatal("could not enable input on a confirmed frame")
	}

	const middle = 3
	for _, state := range []int64{1, 0, 1} {
		if !s.Input(f.Epoch, "button", middle, state) {
			t.Fatalf("middle button state %d was rejected", state)
		}
		l.event(t, proto.InputEvent{Type: proto.InMouseBtn, P1: middle, P2: int32(state)})
	}

	// Switching to view-only while held must send the matching release.
	if !s.SetInput(f.Epoch, false) {
		t.Fatal("could not disable input")
	}
	l.event(t, proto.InputEvent{Type: proto.InMouseBtn, P1: middle})
	if s.Input(f.Epoch, "button", middle, 1) {
		t.Fatal("view-only mode admitted a new press")
	}
	if !s.SetInput(f.Epoch, true) || s.Input(f.Epoch, "button", middle, 0) {
		t.Fatal("middle button was still held after input was re-enabled")
	}
}

func TestRejectMalformedHandshakeAndInputFields(t *testing.T) {
	l := newScript()
	l.host(proto.CtrlHostInfo, proto.U32(1))
	if s, err := Open(context.Background(), l); s != nil || err == nil {
		t.Fatal("accepted malformed handshake")
	}
	select {
	case <-l.Done():
	default:
		t.Fatal("failed handshake retained transport")
	}
	for _, tc := range []struct {
		kind string
		a, b int64
	}{
		{"move", -1, 0}, {"move", 0, 65536}, {"move", 1 << 44, 2},
		{"key", 0, 1}, {"key", 256, 0}, {"key", 5, 2}, {"key", 1<<32 + 1, 1},
		{"button", 0, 1}, {"button", 4, 1}, {"button", 1, -1},
		{"wheel", 119, 0}, {"wheel", 120, 1}, {"wheel", 0, 0}, {"wheel", 12120, 0},
		{"terminal", 1, 1},
	} {
		if _, ok := inputEvent(tc.kind, tc.a, tc.b); ok {
			t.Fatalf("accepted invalid input: %+v", tc)
		}
	}
}

// Inject a complete unit for decoder tests, bypassing wire fragmentation.
func (s *Session) ingest(u desktopcore.AccessUnit, loss bool) error {
	_, _, err := s.ingestUnit(u, loss)
	return err
}

func feed(t *testing.T, s *Session, id uint16, data []byte) {
	t.Helper()
	if err := s.ingest(desktopcore.AccessUnit{ID: id, Data: data}, false); err != nil {
		t.Fatal(err)
	}
}

func TestGapAndBackpressureRequireFreshIDR(t *testing.T) {
	s, l := openScript(t, nil)
	feed(t, s, 1, join(sps, pps, idr))
	f := s.NextFrame()
	confirm(t, s, f)
	if !s.SetInput(f.Epoch, true) || !s.Input(f.Epoch, "key", 65, 1) {
		t.Fatal("no input on confirmed frame")
	}
	l.event(t, proto.InputEvent{Type: proto.InKey, P1: 65, P3: 1})
	feed(t, s, 3, dep) // dropped reference 2
	l.event(t, proto.InputEvent{Type: proto.InKey, P1: 65})
	if st := s.State(); st.Epoch == f.Epoch || st.InputEnabled || st.Presented || s.NextFrame() != nil {
		t.Fatalf("stale state survived a gap: %+v", st)
	}
	if err := s.check(time.Now()); err != nil {
		t.Fatal(err)
	}
	l.expect(t, proto.CtrlKeyframe)
	feed(t, s, 2, idr) // a late IDR must not rewind high water
	feed(t, s, 4, dep)
	if s.NextFrame() != nil {
		t.Fatal("delta/late IDR crossed loss gate")
	}
	feed(t, s, 5, idr) // valid retained CSD in the same stream
	issued := s.NextFrame()
	if issued == nil || !issued.Key {
		t.Fatal("fresh IDR failed to recover")
	}
	for i := uint16(6); i < 6+maxFrames+1; i++ {
		feed(t, s, i, dep) // intentionally stalled codec, overflow pending queue
	}
	if s.NextFrame() != nil || s.Submitted(issued.Epoch, issued.TimeUs) || s.Rendered(f.Epoch, f.TimeUs) {
		t.Fatal("old decoder callbacks or deltas survived queue pressure")
	}
	feed(t, s, 15, dep)
	if s.NextFrame() != nil {
		t.Fatal("dependent after dropped reference escaped")
	}
	feed(t, s, 16, idr)
	f = s.NextFrame()
	confirm(t, s, f)
	if s.State().InputEnabled {
		t.Fatal("recovery implicitly re-enabled control")
	}
}

func TestCodecParametersCannotChangeWithinAnEpoch(t *testing.T) {
	s, _ := openScript(t, nil)
	feed(t, s, 88, join(sps, pps, idr))
	first := s.NextFrame()
	confirm(t, s, first)
	// A different level in the same SPS ID keeps dimensions but changes CSD.
	sps2 := bytes.Clone(sps)
	sps2[7]++
	feed(t, s, 89, join(sps2, pps, idr))
	f := s.NextFrame()
	if f == nil || f.Epoch == first.Epoch || !bytes.Equal(f.SPS, sps2) || s.State().Presented {
		t.Fatal("new codec config reused stale generation")
	}
	confirm(t, s, f)
	if err := s.ingest(desktopcore.AccessUnit{ID: 90, Data: join(header("000000016742001e25a0937f40"), pps, idr)}, false); err == nil {
		t.Fatal("accepted frame disagreeing with handshake dimensions")
	}
}

func TestSmartMouseRequiresCurrentSceneAndGrant(t *testing.T) {
	s, l := openScript(t, nil)
	defer s.Close()
	scene := func(raw string) {
		t.Helper()
		if !s.peerInfo(proto.Blob([]byte(raw))) {
			t.Fatal(raw)
		}
	}
	const game = `{"gameLayoutV1":true,"smartMouseV1":true,"relativeDisplay":2,"gameTag":"0123456789abcdef0123456789abcdef"}`
	scene(game)
	feed(t, s, 1, join(sps, pps, idr))
	frame := issued(t, s)
	confirm(t, s, frame)
	e := frame.Epoch
	if s.Input(e, "relative", 1, -1) || !s.SetInput(e, true) {
		t.Fatal("grant")
	}
	if !bytes.Equal(l.expect(t, proto.CtrlClientInfo), proto.Blob([]byte(`{"gameLayoutV1":true}`))) {
		t.Fatal("layout negotiation")
	}
	if s.State().GameTag != "0123456789abcdef0123456789abcdef" || !s.State().RelativeMouse() || !s.Input(e, "relative", -32767, 32767) {
		t.Fatal("no relative input")
	}
	l.event(t, proto.InputEvent{Type: proto.InMouseRel, P1: -32767, P2: 32767})
	if s.Input(e, "relative", 0, 0) || s.Input(e, "relative", -32768, 1) || s.Input(e, "relative", 1, 32768) || s.Input(e+1, "relative", 1, 1) {
		t.Fatal("invalid motion")
	}
	s.mu.Lock()
	s.state.sceneAt = time.Now().Add(-4 * time.Second)
	s.mu.Unlock()
	if s.State().GameTag != "" || s.Input(e, "relative", 1, 1) {
		t.Fatal("stale scene")
	}
	scene(`{"smartMouseV1":true,"relativeDisplay":2,"gameTag":"bad"}`)
	if s.State().GameTag != "" || !s.State().RelativeMouse() {
		t.Fatal("malformed optional tag")
	}
	for _, raw := range []string{`{"smartMouseV1":true,"relativeDisplay":1}`, `{"relativeDisplay":2}`, `{"smartMouseV1":true}`, `{}`} {
		scene(raw)
		if s.State().GameTag != "" || s.State().RelativeMouse() || s.Input(e, "relative", 1, 2) {
			t.Fatal(raw)
		}
	}
	if !s.Input(e, "move", 1, 2) {
		t.Fatal("legacy absolute")
	}
	l.event(t, proto.InputEvent{Type: proto.InMouseAbs, P1: 1, P2: 2})
}

func TestGameLayoutLateAdvertisement(t *testing.T) {
	s, l := openScript(t, nil)
	defer s.Close()
	feed(t, s, 1, join(sps, pps, idr))
	frame := issued(t, s)
	confirm(t, s, frame)
	if !s.SetInput(frame.Epoch, true) {
		t.Fatal("input")
	}
	done := startReader(t, s)
	defer joinReader(t, s, done)
	report := proto.Blob([]byte(`{"gameLayoutV1":true,"smartMouseV1":true}`))
	l.host(proto.CtrlPeerInfo, report)
	if !bytes.Equal(l.expect(t, proto.CtrlClientInfo), proto.Blob([]byte(`{"gameLayoutV1":true}`))) {
		t.Fatal("capability reply")
	}
	l.host(proto.CtrlPeerInfo, report)
	l.host(proto.CtrlPeerInfo, proto.Blob([]byte(`{"smartMouseV1":true,"relativeDisplay":2}`)))
	waitFor(t, func() bool { return s.State().RelativeMouse() })
	if !s.Input(frame.Epoch, "relative", 3, 4) {
		t.Fatal("missing lock")
	}
	l.event(t, proto.InputEvent{Type: proto.InMouseRel, P1: 3, P2: 4})
}
