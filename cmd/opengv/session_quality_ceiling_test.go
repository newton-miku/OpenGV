package main

import (
	"strings"
	"testing"

	"opengv/internal/desktopcore"
	"opengv/internal/proto"
)

func TestLiveQualityClampFPS(t *testing.T) {
	for _, tc := range []struct {
		name string
		max  int32
		hz   uint32
		in   int32
		want int32
	}{
		{"legacy peer never sees more than 144", 0, 0, 240, desktopcore.LegacyQualityFPS},
		{"declared ceiling is the protocol one", 240, 0, 240, 240},
		{"60 Hz panel reduces 240", 240, 60, 240, 60},
		{"59 Hz panel still gets 60", 240, 59, 60, 60},
		{"legacy cap cannot round up", 0, 144, 145, 144},
		{"advertised cap cannot round up", 164, 165, 165, 164},
		{"display can round up", 165, 164, 165, 165},
		{"keep current is untouched", 240, 60, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := &liveQualityState{peerMaxFPS: tc.max, peerHz: tc.hz}
			if got := q.clampFPS(tc.in); got != tc.want {
				t.Fatalf("clampFPS(%d) = %d, want %d", tc.in, got, tc.want)
			}
		})
	}
}

func TestQualityCeilingNotice(t *testing.T) {
	if got := qualityCeilingNotice(60, 60); !strings.Contains(got, "60 Hz") {
		t.Fatalf("notice %q must name the panel rate", got)
	}
	if got := qualityCeilingNotice(144, 240); strings.Contains(got, "240 Hz") || !strings.Contains(got, "144 fps") {
		t.Fatalf("notice %q should name the protocol limit rather than the panel", got)
	}
	if got := qualityCeilingNotice(desktopcore.LegacyQualityFPS, 0); !strings.Contains(got, "144 fps") {
		t.Fatalf("notice %q must name the legacy ceiling", got)
	}
}

// A 4K240 request against a 60 Hz peer must travel as 60 fps and the reply must
// explain the reduction instead of implying the requested cadence applied.
func TestLiveQualityRequestClampedToPeerPanel(t *testing.T) {
	p := qualityPrefPresenter()
	q := &p.model.quality
	p.model.videoReady = true
	q.supported, q.settings = true, true
	q.peerMaxFPS, q.peerHz = proto.MaxQualityFPS, 60
	if !p.queueQualityLocked(80000, proto.MaxQualityFPS, proto.QualityColorStandard, true) {
		t.Fatal("queueQualityLocked rejected a valid 4K240 request")
	}
	req := <-p.settingsRequests
	if req.Kbps != 80000 || req.FPS != 60 {
		t.Fatalf("wire request %+v, want 80000 kbps at 60 fps", req)
	}
	if q.ceilingNote == "" || q.desiredFPS != 60 {
		t.Fatalf("clamped intent %+v must record the applied cadence", q)
	}
	q.acceptSettings(proto.QualitySettings{ID: req.ID, Kbps: 80000, FPS: 60, Color: proto.QualityColorStandard})
	if q.appliedFPS != 60 || q.busy() {
		t.Fatalf("applied %d fps busy=%v, want 60 and idle", q.appliedFPS, q.busy())
	}
	if !strings.Contains(q.notice, "60 Hz") {
		t.Fatalf("notice %q must explain the reduced ceiling", q.notice)
	}
	if q.ceilingNote != "" {
		t.Fatalf("ceiling note %q must be cleared by the reply", q.ceilingNote)
	}
}
