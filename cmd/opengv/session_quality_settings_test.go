package main

import (
	"strings"
	"testing"
	"time"

	"opengv/internal/proto"
)

// The panel may only show a picture option after the host reported it. A
// request that is still pending, or that times out, must never look applied.
func TestLiveSettingsCommitOnlyAppliedValues(t *testing.T) {
	p := &livePresenter{
		schedule:         func(func()) {},
		qualityRequests:  make(chan proto.QualityChange, 1),
		settingsRequests: make(chan proto.QualitySettings, 1),
	}
	p.model.videoReady, p.model.quality.authorized = true, true
	q := &p.model.quality
	q.supported, q.settings = true, true
	q.selected, q.applied = 8000, 8000
	if !p.requestSettings(12000, 60, proto.QualityColorHDR) {
		t.Fatal("extended settings were advertised")
	}
	if q.color != proto.QualityColorStandard || q.fps != 0 || q.selected != 8000 {
		t.Fatal("pending request was shown as applied")
	}
	req := <-p.settingsRequests
	l := &liveLink{presenter: p}
	fallback := proto.QualitySettings{ID: req.ID, Kbps: req.Kbps, FPS: req.FPS, Color: proto.QualityColorStandard}
	if err := l.applySettingsResult(fallback.Marshal()); err != nil {
		t.Fatal(err)
	}
	if q.color != proto.QualityColorStandard || q.fps != 60 || q.selected != 12000 || q.busy() {
		t.Fatal("applied result was not committed exactly")
	}
	if !strings.Contains(q.notice, "NV12") {
		t.Fatalf("no color fallback notice: %q", q.notice)
	}

	if !p.requestSettings(14000, 144, proto.QualityColorTrue) {
		t.Fatal("cannot change settings after a committed result")
	}
	if q.fps != 60 || q.color != proto.QualityColorStandard {
		t.Fatal("second request leaked into the committed values")
	}
	<-p.settingsRequests
	q.deadline = time.Now()
	q.expire(q.deadline)
	if q.fps != 60 || q.color != proto.QualityColorStandard || q.selected != 12000 || q.busy() || q.notice == "" {
		t.Fatalf("timeout did not restore committed values: %+v", *q)
	}

	if !p.requestSettings(16000, 30, proto.QualityColorStandard) {
		t.Fatal("cannot retry after a timeout")
	}
	rejected := <-p.settingsRequests
	rejected.Kbps = 0
	if err := l.applySettingsResult(rejected.Marshal()); err != nil {
		t.Fatal(err)
	}
	if q.selected != 12000 || q.applied != 12000 || q.fps != 60 || q.appliedFPS != 60 || q.busy() || q.notice == "" {
		t.Fatalf("rejected combination changed committed settings: %+v", *q)
	}
}
