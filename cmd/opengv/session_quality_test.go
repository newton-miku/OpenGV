package main

import (
	"testing"
	"time"

	"opengv/internal/proto"
)

func TestLiveQualityWaitsForMatchingEncoderResult(t *testing.T) {
	p := &livePresenter{schedule: func(func()) {}, qualityRequests: make(chan proto.QualityChange, 1)}
	p.model.videoReady, p.model.quality.authorized = true, true
	p.model.quality.selected, p.model.quality.applied = 8000, 8000
	if p.requestQuality(30000) {
		t.Fatal("capability was not advertised")
	}
	p.model.quality.supported = true
	if p.requestQuality(-1) || !p.requestQuality(30000) || p.requestQuality(14000) {
		t.Fatal("invalid request gating")
	}
	l := &liveLink{presenter: p}
	q := &p.model.quality
	req := <-p.qualityRequests
	l.noteBitrate(proto.U32(7800))
	if err := l.applyQualityResult((proto.QualityChange{ID: req.ID + 1, Kbps: req.Kbps}).Marshal()); err != nil {
		t.Fatal(err)
	}
	if q.pending != req || q.selected != 8000 || q.applied != 7800 {
		t.Fatal("telemetry or stale result settled the request")
	}
	q.deadline = time.Now()
	q.expire(q.deadline)
	if q.pending.ID != 0 || q.notice == "" || q.selected != 8000 {
		t.Fatal("timeout did not preserve the selected preset")
	}
	if !p.requestQuality(30000) {
		t.Fatal("cannot retry after timeout")
	}
	next := <-p.qualityRequests
	if req.ID == next.ID {
		t.Fatal("retry reused an ID")
	}
	if err := l.applyQualityResult(req.Marshal()); err != nil || q.pending != next {
		t.Fatal("late reply settled retry")
	}
	if err := l.applyQualityResult((proto.QualityChange{ID: next.ID}).Marshal()); err != nil || q.notice == "" || q.selected != 8000 || q.pending.ID != 0 {
		t.Fatal("encoder failure was not shown")
	}
	if !p.requestQuality(14000) {
		t.Fatal("cannot select after failure")
	}
	if err := l.applyQualityResult((<-p.qualityRequests).Marshal()); err != nil || q.selected != 14000 || q.applied != 14000 || q.pending.ID != 0 || q.notice != "" {
		t.Fatal("encoder success was not committed")
	}
}
