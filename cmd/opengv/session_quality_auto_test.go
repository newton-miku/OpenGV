package main

import (
	"context"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"opengv/internal/desktopui"
	"opengv/internal/ident"
	"opengv/internal/mediapref"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

func TestLiveAutoQualityRecommendation(t *testing.T) {
	seed := initialQualityEvidence{w: 1920, h: 1080, route: qualityLAN, encoder: "H.264 · NVENC", localHz: 144, peerHz: 144, activeKbps: 8000, activeFPS: 30}
	for _, tc := range []struct {
		name      string
		change    func(*initialQualityEvidence)
		kbps, fps int32
		done      bool
	}{
		{"both high-refresh LAN", nil, 15000, 144, true},
		{"viewer 59.94", func(e *initialQualityEvidence) { e.localHz = 59 }, 7500, 60, true},
		{"peer 119.9", func(e *initialQualityEvidence) { e.peerHz = 119 }, 12500, 120, true},
		{"peer 143.9", func(e *initialQualityEvidence) { e.peerHz = 143 }, 15000, 144, true},
		{"known low refresh", func(e *initialQualityEvidence) { e.localHz = 50 }, 5000, 30, true},
		{"24 Hz no tier", func(e *initialQualityEvidence) { e.peerHz = 24 }, 0, 0, true},
		{"unknown peer FPS is not Hz", func(e *initialQualityEvidence) { e.peerHz, e.activeFPS = 0, 144 }, 5000, 30, true},
		{"implausible window Hz", func(e *initialQualityEvidence) { e.localHz, e.activeKbps = 1001, 3500 }, 3500, 30, true},
		{"unverified and low encoder target", func(e *initialQualityEvidence) { e.localHz, e.activeFPS = 0, 15 }, 0, 0, true},
		{"reflexive direct", func(e *initialQualityEvidence) { e.route, e.relayCap = qualityDirect, 2400 }, 10000, 90, true},
		{"capped TURN", func(e *initialQualityEvidence) { e.route, e.relayCap = qualityRelay, 2700 }, 2700, 30, true},
		{"TURN no grant", func(e *initialQualityEvidence) { e.route = qualityRelay }, 0, 0, false},
		{"TURN invalid cap", func(e *initialQualityEvidence) { e.route, e.relayCap = qualityRelay, 999 }, 0, 0, false},
		{"unknown path", func(e *initialQualityEvidence) { e.route = qualityUnknown }, 0, 0, false},
		{"generic startup", func(e *initialQualityEvidence) { e.encoder = "H.264 · Media Foundation" }, 0, 0, false},
		{"no forged hardware substring", func(e *initialQualityEvidence) { e.encoder = "not NVENC" }, 0, 0, false},
		{"MFT hardware", func(e *initialQualityEvidence) { e.encoder = "H.264 · MF 硬件" }, 10000, 90, true},
		{"MFT software", func(e *initialQualityEvidence) { e.encoder = "H.264 · MF 软件"; e.activeKbps = 3750 }, 3750, 30, true},
		{"720p", func(e *initialQualityEvidence) { e.w, e.h, e.localHz = 1280, 720, 60 }, 3750, 60, true},
		{"portrait QHD", func(e *initialQualityEvidence) { e.w, e.h = 1440, 2560 }, 24000, 144, true},
		{"4K", func(e *initialQualityEvidence) { e.w, e.h = 3840, 2160 }, 60480, 144, true},
		{"UHD legacy", func(e *initialQualityEvidence) { e.w, e.h, e.localHz, e.peerHz = 3840, 2160, 240, 240 }, 60480, 144, true},
		{"UHD 165", func(e *initialQualityEvidence) {
			e.w, e.h, e.localHz, e.peerHz, e.peerMaxFPS = 3840, 2160, 164, 240, 240
		}, 69300, 165, true},
		{"UHD 240", func(e *initialQualityEvidence) {
			e.w, e.h, e.localHz, e.peerHz, e.peerMaxFPS = 3840, 2160, 240, 239, 240
		}, 100000, 240, true},
		{"UHD limited", func(e *initialQualityEvidence) { e.w, e.h, e.peerMaxFPS = 3840, 2160, 120 }, 50400, 120, true},
		{"UHD WAN", func(e *initialQualityEvidence) { e.w, e.h, e.route = 3840, 2160, qualityDirect }, 18000, 60, true},
		{"8K", func(e *initialQualityEvidence) { e.w, e.h = 7680, 4320 }, 16000, 30, true},
		{"invalid buffer shape", func(e *initialQualityEvidence) { e.w = 17 }, 0, 0, false},
		{"missing target kbps", func(e *initialQualityEvidence) { e.activeKbps = 0 }, 0, 0, false},
		{"missing target cadence", func(e *initialQualityEvidence) { e.activeFPS = 0 }, 0, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := seed
			if tc.change != nil {
				tc.change(&e)
			}
			c := recommendInitialQuality(e)
			if c.kbps != tc.kbps || c.fps != tc.fps || c.done != tc.done || c.reason == "" {
				t.Fatalf("choice = %+v", c)
			}
		})
	}
}

func TestLiveAutoQualityRouteEvidence(t *testing.T) {
	lan := directSessionConnection(&net.TCPAddr{IP: net.IPv4(10, 1, 2, 3)})
	wan := directSessionConnection(&net.TCPAddr{IP: net.IPv4(203, 0, 113, 10)})
	hostPair := accountDesktopConnection(nat.ProbeResult{Route: "direct", LocalCandidate: "host", RemoteCandidate: "host", AddressFamily: "IPv4"})
	relay := accountDesktopConnection(nat.ProbeResult{Route: "relay", LocalCandidate: "srflx", RemoteCandidate: "relay"})
	for _, tc := range []struct {
		c    desktopui.SessionConnection
		want initialQualityRoute
	}{
		{lan, qualityLAN}, {wan, qualityDirect}, {hostPair, qualityDirect}, {relay, qualityRelay},
		{directSessionConnection(nil), qualityUnknown}, {accountDesktopConnection(nat.ProbeResult{}), qualityUnknown},
		{desktopui.SessionConnection{Transport: "UDP relay"}, qualityUnknown},
		{desktopui.SessionConnection{Transport: "UDP relay", ICEPair: "srflx / host"}, qualityUnknown},
		{desktopui.SessionConnection{Transport: "ICE 直连", ICEPair: "relay / host"}, qualityUnknown},
		{desktopui.SessionConnection{Transport: "UDP P2P", ICEPair: "unfamiliar / host"}, qualityUnknown},
	} {
		if r := classifyInitialQualityRoute(tc.c); r != tc.want {
			t.Fatalf("%+v: route %v, want %v", tc.c, r, tc.want)
		}
	}
}

// No profiles, native probes, codecs or sockets: actual presenter/protocol methods
// receive a fixed synthetic NV12 buffer and metadata packets.
func autoSessionFixture() (*livePresenter, *liveLink, ident.PeerInfo) {
	p := qualityPrefPresenter()
	p.model.quality.negWidth, p.model.quality.negHeight = 1280, 720
	p.model.conn = directSessionConnection(&net.TCPAddr{IP: net.IPv4(10, 0, 0, 1)})
	p.readWindowHz = func() uint32 { return 144 }
	l := &liveLink{presenter: p}
	info := ident.PeerInfo{Encoder: "H.264 · NVENC", QualityControlV1: true, QualitySettingsV1: true, DisplayRefreshHz: 143, ActiveVideoKbps: 8000, ActiveVideoFPS: 30}
	return p, l, info
}

func installAutoChoice(p *livePresenter) {
	p.prepareSessionQuality(false, func() (mediapref.StreamQuality, bool, bool) { return mediapref.StreamQuality{}, true, false })
}

func initialSyntheticFrame(p *livePresenter) {
	p.frame(1280, 720, make([]byte, 1280*720*3/2), nil)
}

func takeAutoSettings(t *testing.T, p *livePresenter) proto.QualitySettings {
	t.Helper()
	if len(p.settingsRequests) != 1 || len(p.qualityRequests) != 0 {
		t.Fatal("expected exactly one combined request")
	}
	return <-p.settingsRequests
}

func TestLiveAutoQualityAdmissionAndPreferencePrecedence(t *testing.T) {
	for _, why := range []string{"no grant", "watch", "view window", "video only", "v1 only", "no bitrate capability", "ended", "closed", "bad/future pref", "missing pixels", "damaged pixels", "placeholder encoder", "unknown route", "TURN without cap"} {
		t.Run(why, func(t *testing.T) {
			p, l, info := autoSessionFixture()
			probeCalls := 0
			p.readWindowHz = func() uint32 { probeCalls++; return 144 }
			switch why {
			case "no grant":
				p.model.quality.authorized = false
			case "watch":
				l.watchOnly = true
			case "video only":
				l.videoOnly = true
			case "v1 only":
				info.QualitySettingsV1 = false
			case "no bitrate capability":
				info.QualityControlV1 = false
			case "ended":
				p.model.ended = true
			case "closed":
				p.close()
			case "placeholder encoder":
				info.Encoder = "H.264 · Media Foundation"
			case "unknown route":
				p.model.conn = accountDesktopConnection(nat.ProbeResult{})
				info.Transport = "LAN P2P"
			case "TURN without cap":
				l.desktop = &nat.DesktopPeer{}
				p.model.conn = accountDesktopConnection(nat.ProbeResult{Route: "relay", LocalCandidate: "host", RemoteCandidate: "relay"})
			}
			p.prepareSessionQuality(why == "view window", func() (mediapref.StreamQuality, bool, bool) {
				if why == "view window" {
					t.Fatal("viewing accessed control preferences")
				}
				return mediapref.StreamQuality{}, why != "bad/future pref", false
			})
			l.applyPeerInfo(prefPeerInfo(t, info))
			switch why {
			case "missing pixels":
			case "damaged pixels":
				p.frame(1280, 720, []byte{0}, nil)
			default:
				initialSyntheticFrame(p)
			}
			p.probeQualityWindow()
			p.probeQualityWindow()
			requireQuietQuality(t, p)
			if q := &p.model.quality; q.nextID != 0 || q.busy() || q.desiredKbps != 0 || q.selected != 8000 {
				t.Fatalf("gates: %+v", *q)
			}
			wantReads := 0
			if why == "placeholder encoder" || why == "unknown route" || why == "TURN without cap" {
				wantReads = 1
			}
			if probeCalls != wantReads {
				t.Fatalf("window probe ran %d times, expected %d", probeCalls, wantReads)
			}
		})
	}
	p, l, info := autoSessionFixture()
	p.readWindowHz = func() uint32 { t.Fatal("saved values probed monitor"); return 0 }
	p.prepareSessionQuality(false, func() (mediapref.StreamQuality, bool, bool) {
		return mediapref.StreamQuality{Kbps: 21750, FPS: 90}, false, true
	})
	installAutoChoice(p) // late auto result does not consume a restored preference
	l.applyPeerInfo(prefPeerInfo(t, info))
	initialSyntheticFrame(p)
	p.probeQualityWindow()
	if got := takeAutoSettings(t, p); got.Kbps != 21750 || got.FPS != 90 || p.model.quality.automatic {
		t.Fatalf("saved override: %+v", got)
	}
}

func TestLiveAutoQualityStaticFirstFrameAndMatchedAckOnly(t *testing.T) {
	for _, pixelsFirst := range []bool{true, false} {
		t.Run(fmt.Sprintf("pixelsFirst=%v", pixelsFirst), func(t *testing.T) {
			p, l, info := autoSessionFixture()
			installAutoChoice(p)
			if pixelsFirst {
				initialSyntheticFrame(p)
			}
			requireQuietQuality(t, p)
			l.applyPeerInfo(prefPeerInfo(t, info))
			if !pixelsFirst {
				initialSyntheticFrame(p)
			}
			requireQuietQuality(t, p)
			p.model.stats.FPS, p.model.stats.Bitrate = "0.0 fps", "0.0 Mbps" // static content, not a slow link
			p.probeQualityWindow()
			req := takeAutoSettings(t, p)
			if req.Kbps != 7500 || req.FPS != 144 || req.ID == 0 {
				t.Fatalf("initial request = %+v", req)
			}
			var s desktopui.Session
			p.model.projectQuality(&s, false)
			if !s.QualityAutomatic || !s.QualityBusy || s.QualityFPS != 0 || s.QualityAppliedFPS != 30 || s.QualityKbps != 8000 || s.QualityDesiredFPS != 144 || !strings.Contains(s.QualityAutoReason, "1280×720") {
				t.Fatalf("premature selection: %+v", p.model.quality)
			}
			wrong := req
			wrong.ID++
			if err := l.applySettingsResult(wrong.Marshal()); err != nil {
				t.Fatal(err)
			}
			if err := l.applyQualityResult((proto.QualityChange{ID: req.ID, Kbps: 6000}).Marshal()); err != nil {
				t.Fatal(err)
			}
			if !p.model.quality.busy() || p.model.quality.selected != 8000 {
				t.Fatal("unmatched ACK committed")
			}
			ack := req
			ack.Kbps, ack.FPS = 7000, 60
			if err := l.applySettingsResult(ack.Marshal()); err != nil {
				t.Fatal(err)
			}
			l.noteBitrate(proto.U32(6300))
			l.applySettingsResult(ack.Marshal()) // duplicate cannot overwrite adaptation
			p.model.projectQuality(&s, false)
			if !s.QualityAutomatic || s.QualityBusy || s.QualityKbps != 7000 || s.QualityFPS != 60 || s.QualityAppliedKbps != 6300 || s.QualityDesiredFPS != 144 {
				t.Fatalf("ACK / adaptation: %+v", p.model.quality)
			}
			l.applyPeerInfo(prefPeerInfo(t, info))
			initialSyntheticFrame(p)
			p.probeQualityWindow()
			requireQuietQuality(t, p)
			if p.model.quality.nextID != req.ID {
				t.Fatal("recommendation repeated")
			}
		})
	}
}

func TestLiveAutoQualityLateWindowReadingYieldsToManual(t *testing.T) {
	p, l, info := autoSessionFixture()
	installAutoChoice(p)
	l.applyPeerInfo(prefPeerInfo(t, info))
	initialSyntheticFrame(p)
	started, release, exited := make(chan struct{}), make(chan struct{}), make(chan struct{})
	p.readWindowHz = func() uint32 { close(started); <-release; return 144 }
	go func() { defer close(exited); p.probeQualityWindow() }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("probe did not start")
	}
	// No UI lock is held during the mode read. The explicit click is queued first.
	if !p.requestSettings(19500, 60, 0) {
		close(release)
		<-exited
		t.Fatal("manual click lost")
	}
	close(release)
	<-exited
	req := takeAutoSettings(t, p)
	if req.Kbps != 19500 || req.FPS != 60 || p.model.quality.automatic || p.model.quality.autoReason != "" {
		t.Fatalf("manual lost: %+v", p.model.quality)
	}
	if err := l.applySettingsResult(req.Marshal()); err != nil {
		t.Fatal(err)
	}
	l.applyPeerInfo(prefPeerInfo(t, info))
	p.probeQualityWindow()
	requireQuietQuality(t, p)
}

func TestLiveAutoQualityPendingThenLatestManual(t *testing.T) {
	for _, status := range []string{"applied", "rejected", "timeout"} {
		t.Run(status, func(t *testing.T) {
			p, l, info := autoSessionFixture()
			installAutoChoice(p)
			l.applyPeerInfo(prefPeerInfo(t, info))
			initialSyntheticFrame(p)
			p.probeQualityWindow()
			auto := takeAutoSettings(t, p)
			if !p.requestSettings(14000, 30, 0) || !p.requestSettings(18500, 90, 0) || p.requestSettings(-1, 144, 0) {
				t.Fatal("deferred click gating")
			}
			requireQuietQuality(t, p)
			q := &p.model.quality
			if q.automatic || q.desiredFPS != 90 || q.selected != 8000 || !q.busy() {
				t.Fatalf("manual intent in flight: %+v", *q)
			}
			settled := auto
			if status == "rejected" {
				settled.Kbps = 0
			}
			if status == "timeout" {
				q.deadline = time.Now().Add(-time.Second)
			}
			if err := l.applySettingsResult(settled.Marshal()); err != nil {
				t.Fatal(err)
			}
			manual := takeAutoSettings(t, p)
			if manual.ID == auto.ID || manual.Kbps != 18500 || manual.FPS != 90 {
				t.Fatalf("deferred request %+v", manual)
			}
			if err := l.applySettingsResult(auto.Marshal()); err != nil || q.pendingSettings != manual {
				t.Fatalf("stale ACK: %v %+v", err, *q)
			}
			if err := l.applySettingsResult(manual.Marshal()); err != nil || q.selected != 18500 || q.fps != 90 || q.automatic || q.busy() {
				t.Fatalf("manual settle: %v %+v", err, *q)
			}
			l.applyPeerInfo(prefPeerInfo(t, info))
			p.probeQualityWindow()
			requireQuietQuality(t, p)
		})
	}
}

func TestLiveAutoQualityNoReopenOrStaleMonitor(t *testing.T) {
	for _, reason := range []string{"already matches", "source changed", "manual display switch"} {
		t.Run(reason, func(t *testing.T) {
			p, l, info := autoSessionFixture()
			installAutoChoice(p)
			if reason == "already matches" {
				info.ActiveVideoKbps, info.ActiveVideoFPS = 7500, 144
			}
			if reason == "source changed" {
				p.model.quality.negWidth = 1920
				info.ActiveVideoKbps, info.ActiveVideoFPS = 2500, 30
			}
			l.applyPeerInfo(prefPeerInfo(t, info))
			initialSyntheticFrame(p)
			if reason == "manual display switch" {
				p.model.displaySwitchV1 = true
				p.model.displays = []string{"a", "b"}
				p.displayRequests = make(chan int, 1)
				if !p.requestDisplay(1) {
					t.Fatal("switch")
				}
				p.frame(1280, 720, make([]byte, 1280*720*3/2), &liveDisplayCommit{index: 1})
			}
			p.probeQualityWindow()
			requireQuietQuality(t, p)
			if !p.model.quality.autoDone || !p.model.quality.automatic || p.model.quality.selected != 8000 || p.model.quality.fps != 0 {
				t.Fatalf("no-op promoted unacknowledged selection %+v", p.model.quality)
			}
		})
	}
}

// A typed control link plus the real stats ticker. No ICE peer or OS socket is
// constructed: if the runtime starts touching any other channel the test fails.
type qualitySampleLink struct {
	nat.DesktopLink
	route nat.ProbeResult
}

func (f *qualitySampleLink) Route() (nat.ProbeResult, error) { return f.route, nil }
func (f *qualitySampleLink) WriteControl(_ context.Context, typ uint32, _ []byte) error {
	if typ != proto.CtrlPing {
		return fmt.Errorf("unexpected packet %d", typ)
	}
	return nil
}

func TestLiveAutoQualityLateRouteThroughSampler(t *testing.T) {
	p, l, info := autoSessionFixture()
	installAutoChoice(p)
	p.model.conn = accountDesktopConnection(nat.ProbeResult{})
	l.desktop = &qualitySampleLink{route: nat.ProbeResult{Route: "relay", LocalCandidate: "host", RemoteCandidate: "relay"}}
	info.RelayMaxKbps = 2500
	info.Transport = "LAN P2P" // network still unknown locally
	l.applyPeerInfo(prefPeerInfo(t, info))
	initialSyntheticFrame(p)
	p.probeQualityWindow()
	requireQuietQuality(t, p)
	ctx, cancel := context.WithCancel(context.Background())
	l.desktopCtx, l.started = ctx, time.Now()
	exited := make(chan error, 1)
	go func() { exited <- l.sample(ctx, nil) }()
	defer func() {
		cancel()
		if err := <-exited; err != nil {
			t.Errorf("sampler: %v", err)
		}
	}()
	select {
	case req := <-p.settingsRequests:
		if req.Kbps != 2500 || req.FPS != 30 {
			t.Fatalf("route grant: %+v", req)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("route edge did not release the recommendation")
	}
}
