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

func TestRevocationInvalidatesAllCallbacksAndStopsReaders(t *testing.T) {
	ctx, revoke := context.WithCancelCause(context.Background())
	defer revoke(nil)
	s, l := openWith(t, ctx, nil)
	done := startReader(t, s)
	select {
	case l.audio <- []byte{7}:
	case <-time.After(time.Second):
		t.Fatal("media readers did not start")
	}
	feed(t, s, 19, join(sps, pps, idr))
	f := issued(t, s)
	confirm(t, s, f)
	if !s.SetInput(f.Epoch, true) || !s.Input(f.Epoch, "key", 65, 1) {
		t.Fatal("failed to hold key before revocation")
	}
	l.event(t, proto.InputEvent{Type: proto.InKey, P1: 65, P3: 1})
	feed(t, s, 20, dep)
	pending := issued(t, s)
	reason := errors.New("test admission revoked")
	revoke(reason)
	if s.State().Epoch != 0 || s.NextFrame() != nil || s.Submitted(f.Epoch, pending.TimeUs) || s.Rendered(f.Epoch, f.TimeUs) || s.SetInput(f.Epoch, true) || s.Input(f.Epoch, "key", 65, 0) || s.SwitchDisplay(f.Epoch, 0) {
		t.Fatal("revoked admission retained callback or input authority")
	}
	select {
	case err := <-done:
		if !errors.Is(err, reason) {
			t.Fatalf("revocation cause lost: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("revocation did not interrupt media readers")
	}
	select {
	case <-l.Done():
	default:
		t.Fatal("revocation left transport open")
	}
	for len(l.sent) > 0 {
		if m := <-l.sent; m.Type != proto.CtrlKeyframe {
			t.Fatalf("write on revoked admission: %d", m.Type)
		}
	}
}

func TestCanceledBeforeRunClosesIdleTransport(t *testing.T) {
	ctx, revoke := context.WithCancel(context.Background())
	s, l := openWith(t, ctx, nil)
	revoke()
	select {
	case <-l.Done():
	case <-time.After(time.Second):
		t.Fatal("idle transport survived parent cancellation")
	}
	if err := s.Run(context.Background()); err == nil || s.State().Epoch != 0 {
		t.Fatal("revoked idle session started")
	}
}

func TestSubmissionDoesNotSatisfyPresentationDeadline(t *testing.T) {
	s, l := openScript(t, nil)
	feed(t, s, 12, join(sps, pps, idr))
	f := s.NextFrame()
	if f == nil || !s.Submitted(f.Epoch, f.TimeUs) || s.check(time.Now().Add(firstTimeout+time.Second)) == nil {
		t.Fatal("submission incorrectly met first real presentation deadline")
	}
	if !s.Rendered(f.Epoch, f.TimeUs) || s.check(time.Now().Add(firstTimeout+time.Second)) != nil {
		t.Fatal("matching presentation did not settle deadline")
	}
	done := startReader(t, s)
	defer joinReader(t, s, done)
	l.host(proto.CtrlPeerInfo, proto.Blob([]byte(`{"displaySwitchV1":true}`)))
	waitFor(t, func() bool { return s.State().SwitchSupported })
	if !s.SwitchDisplay(f.Epoch, 0) {
		t.Fatal("switch was not sent")
	}
	req, err := proto.ParseDisplaySwitchRequest(l.expect(t, proto.CtrlDisplaySwitch))
	if err != nil || s.check(time.Now().Add(switchTimeout+time.Second)) == nil {
		t.Fatal("switch waited without a receipt deadline")
	}
	r := proto.DisplaySwitchResult{ID: req.ID, Index: 0, Width: 158, Height: 92, FirstFrame: 13}
	if err := s.receipt(r); err != nil || s.check(time.Now().Add(frameTimeout+time.Second)) == nil {
		t.Fatal("a valid switch receipt alone met the presentation deadline")
	}
}

func TestBoundedSubmittedLedgerAndNonblockingFramePoll(t *testing.T) {
	s, _ := openScript(t, nil)
	s.mu.Lock()
	ready := make(chan *Frame, 1)
	go func() { ready <- s.NextFrame() }()
	select {
	case f := <-ready:
		s.mu.Unlock()
		if f != nil {
			t.Fatal("poll returned a frame while ingest held the lock")
		}
	case <-time.After(time.Second):
		s.mu.Unlock()
		t.Fatal("poll blocked the Android pump")
	}
	feed(t, s, 90, join(sps, pps, idr))
	f := issued(t, s)
	confirm(t, s, f)
	for i := 0; i < maxReceipts; i++ {
		feed(t, s, uint16(91+i), dep)
		f = issued(t, s)
		if !s.Submitted(f.Epoch, f.TimeUs) {
			t.Fatal("unfilled receipt ledger rejected submission")
		}
	}
	feed(t, s, 91+maxReceipts, dep)
	if s.NextFrame() != nil || s.Rendered(f.Epoch, f.TimeUs+1) || !s.Rendered(f.Epoch, f.TimeUs) || s.Rendered(f.Epoch, f.TimeUs) {
		t.Fatal("receipt watermark, replay or unknown PTS accepted")
	}
	if fresh := s.NextFrame(); fresh == nil || fresh.Epoch != f.Epoch || fresh.TimeUs <= f.TimeUs {
		t.Fatal("consuming the watermark did not release bounded frame space")
	}
}

func TestVideoAndSwitchStagingByteBudgets(t *testing.T) {
	s, _ := openScript(t, nil)
	feed(t, s, 70, join(sps, pps, idr))
	old := issued(t, s)
	confirm(t, s, old)
	// Within the shared assembler AU bound, but two AUs cannot fit in the
	// pending byte budget. Avoid Android allocation/decoder assumptions here.
	big := append(bytes.Clone(dep), bytes.Repeat([]byte{0x5a}, maxBytes/2)...)
	feed(t, s, 71, big)
	feed(t, s, 72, big)
	if s.State().Epoch == old.Epoch || s.State().Presented || s.NextFrame() != nil {
		t.Fatal("queue dropped a reference but retained dependent frames")
	}
	feed(t, s, 73, idr)
	confirm(t, s, issued(t, s))
	var stage displayChange
	for i := 0; i < maxFrames+2; i++ {
		stage.remember(desktopcore.AccessUnit{ID: uint16(i), Data: dep})
	}
	if len(stage.tail) != maxFrames || stage.tail[0].ID != 2 || stage.bytes != maxFrames*len(dep) {
		t.Fatal("in-flight switch tail exceeded AU count")
	}
	stage.remember(desktopcore.AccessUnit{ID: 50, Data: big})
	stage.remember(desktopcore.AccessUnit{ID: 51, Data: big})
	if len(stage.tail) != 1 || stage.tail[0].ID != 51 || stage.bytes > maxBytes {
		t.Fatal("in-flight switch tail exceeded byte budget")
	}
}

func TestReplacementDecoderRejectsOnlyOutstandingFrame(t *testing.T) {
	s, l := openWith(t, context.Background(), nil)
	defer s.Close()
	feed(t, s, 1, join(sps, pps, idr))
	first := issued(t, s)
	confirm(t, s, first)
	if !s.SetInput(first.Epoch, true) || !s.Input(first.Epoch, "key", 65, 1) {
		t.Fatal("hold")
	}
	l.event(t, proto.InputEvent{Type: proto.InKey, P1: 65, P3: 1})
	feed(t, s, 2, dep)
	queued := issued(t, s)
	if !s.Submitted(queued.Epoch, queued.TimeUs) {
		t.Fatal("submit")
	}
	feed(t, s, 3, dep)
	delta := issued(t, s)
	if s.RejectFrame(delta.Epoch+1, delta.TimeUs) || s.RejectFrame(delta.Epoch, queued.TimeUs) || s.RejectFrame(delta.Epoch, 0) {
		t.Fatal("wrong offer accepted")
	}
	if !s.RejectFrame(delta.Epoch, delta.TimeUs) {
		t.Fatal("rejection failed")
	}
	l.event(t, proto.InputEvent{Type: proto.InKey, P1: 65})
	if s.State().Presented || s.State().InputEnabled || s.Rendered(queued.Epoch, queued.TimeUs) || s.Submitted(delta.Epoch, delta.TimeUs) {
		t.Fatal("old decoder still live")
	}
	now := time.Now().Add(keyInterval)
	if err := s.check(now); err != nil {
		t.Fatal(err)
	}
	l.expect(t, proto.CtrlKeyframe)
	if err := s.check(now.Add(keyInterval / 2)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-l.sent:
		t.Fatal("duplicate recovery request inside keyframe interval")
	default:
	}
	feed(t, s, 4, dep)
	if s.NextFrame() != nil {
		t.Fatal("orphan delta")
	}
	feed(t, s, 5, join(sps, pps, idr))
	fresh := issued(t, s)
	if !fresh.Key || fresh.Epoch <= first.Epoch || s.RejectFrame(delta.Epoch, delta.TimeUs) {
		t.Fatal("new epoch")
	}
	confirm(t, s, fresh)
	if !s.State().Presented || s.State().InputEnabled {
		t.Fatal("unexpected input restoration")
	}
}
