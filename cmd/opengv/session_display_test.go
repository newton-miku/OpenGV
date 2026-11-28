package main

import (
	"slices"
	"testing"

	"opengv/internal/proto"
)

func TestLiveDisplayTransitionRejectsMismatches(t *testing.T) {
	req := proto.DisplaySwitchRequest{ID: 3, Index: 1}
	tx := liveDisplayTransition{request: req}
	r := proto.DisplaySwitchResult{ID: 2, Index: 1, Width: 1280, Height: 720, FirstFrame: 65535}
	if ok, err := tx.acknowledge(r, 0, 2); ok || err != nil || tx.reply.ID != 0 {
		t.Fatalf("stale result changed transaction: %+v, %v", tx.reply, err)
	}
	r.ID = req.ID
	for _, status := range []uint32{proto.DisplaySwitchRejected, proto.DisplaySwitchRestored, 99} {
		bad := r
		bad.Status = status
		if ok, err := tx.acknowledge(bad, 0, 2); ok || err == nil {
			t.Fatalf("accepted mismatched response %+v", bad)
		}
	}
	bad := r
	bad.Height = 719
	if ok, err := tx.acknowledge(bad, 0, 2); ok || err == nil {
		t.Fatal("accepted invalid NV12 geometry")
	}
	if ok, err := tx.acknowledge(r, 0, 2); !ok || err != nil {
		t.Fatalf("valid switch: %v, %v", ok, err)
	}
	if tx.accepts(65534) || !tx.accepts(65535) || !tx.accepts(0) {
		t.Fatal("bad frame boundary around uint16 wraparound")
	}
	if ok, err := tx.acknowledge(r, 0, 2); ok || err != nil {
		t.Fatal("duplicate result changed transaction")
	}
}

func TestLiveDisplayReplayOrdersAndBoundsTail(t *testing.T) {
	var tx liveDisplayTransition
	for _, id := range []uint16{0, 65533, 65535, 1, 65534} {
		tx.remember(sessionAccessUnit{id: id, data: []byte{1}})
	}
	var ids []uint16
	for _, u := range tx.replay(65535) {
		ids = append(ids, u.id)
	}
	if !slices.Equal(ids, []uint16{65535, 0, 1}) || len(tx.tail) != 0 || tx.bytes != 0 {
		t.Fatalf("replay = %v, tail = %d, bytes = %d", ids, len(tx.tail), tx.bytes)
	}
	for i := uint16(0); i < 2*liveDisplayTailUnits; i++ {
		tx.remember(sessionAccessUnit{id: i, data: []byte{1}})
	}
	if len(tx.tail) != liveDisplayTailUnits || tx.tail[0].id != liveDisplayTailUnits {
		t.Fatal("tail unit limit was not enforced")
	}
	block := make([]byte, liveDisplayTailBytes/2+1)
	for i := uint16(100); i < 110; i++ {
		tx.remember(sessionAccessUnit{id: i, data: block})
	}
	if len(tx.tail) != 1 || tx.tail[0].id != 109 || tx.bytes != len(block) {
		t.Fatal("tail byte limit was not enforced")
	}
}

func TestLiveDisplayPresenterCommitsOnlyWithPixels(t *testing.T) {
	var model liveSessionModel
	var next liveFrame
	var queued []func()
	p := &livePresenter{
		model:           liveSessionModel{displays: []string{"First", "Second", "Third"}, displayName: "First"},
		displayRequests: make(chan int, 1),
		schedule:        func(f func()) { queued = append(queued, f) },
		apply:           func(m liveSessionModel, f liveFrame) []byte { model, next = m, f; return nil },
	}
	flush := func() {
		t.Helper()
		if len(queued) != 1 {
			t.Fatalf("queued updates = %d", len(queued))
		}
		f := queued[0]
		queued = nil
		f()
	}
	p.requestDisplay(1)
	p.frame(2, 2, make([]byte, 6), nil)
	flush()
	p.requestDisplay(1)
	if len(p.displayRequests) != 0 {
		t.Fatal("requested without negotiated capability")
	}
	p.update(func(m *liveSessionModel) { m.displaySwitchV1 = true })
	p.requestDisplay(0)
	p.requestDisplay(-1)
	p.requestDisplay(3)
	p.requestDisplay(1)
	p.requestDisplay(2)
	if len(p.displayRequests) != 1 || <-p.displayRequests != 1 {
		t.Fatal("viewer admitted an invalid or duplicate switch")
	}
	flush()
	if model.displayIndex != 0 || model.displayName != "First" || !model.displayBusy || next.pix != nil {
		t.Fatalf("pending switch changed active view: %+v, %+v", model, next)
	}
	p.frame(4, 2, make([]byte, 12), &liveDisplayCommit{index: 1})
	flush()
	if model.displayIndex != 1 || model.displayName != "Second" || model.displayBusy ||
		model.displayNotice != "" || model.stats.Resolution != "4 × 2" || next.w != 4 || len(next.pix) != 12 {
		t.Fatalf("resolution and label were not committed with pixels: %+v, %+v", model, next)
	}
	p.close()
	p.requestDisplay(0)
	if len(p.displayRequests) != 0 || len(queued) != 0 {
		t.Fatal("closed window scheduled a request")
	}
}
