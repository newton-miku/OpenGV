package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"opengv/internal/desktopui"
	"opengv/internal/ident"
	"opengv/internal/mediapref"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

func qualityPrefPresenter() *livePresenter {
	return &livePresenter{
		schedule:         func(func()) {},
		qualityRequests:  make(chan proto.QualityChange, 1),
		settingsRequests: make(chan proto.QualitySettings, 1),
		model:            liveSessionModel{quality: liveQualityState{authorized: true, selected: 8000, applied: 8000, appliedFPS: 30}},
	}
}

func prefPeerInfo(t *testing.T, info ident.PeerInfo) []byte {
	t.Helper()
	b, err := json.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func requireQuietQuality(t *testing.T, p *livePresenter) {
	t.Helper()
	if len(p.qualityRequests) != 0 || len(p.settingsRequests) != 0 {
		t.Fatal("unexpected request on a quality mailbox")
	}
}

func TestLiveSavedQualityBothEdgesAndAllTiers(t *testing.T) {
	for i, fps := range []int32{30, 60, 90, 144} {
		t.Run(fmt.Sprint(fps), func(t *testing.T) {
			p := qualityPrefPresenter()
			l := &liveLink{presenter: p}
			p.prepareSessionQuality(false, func() (mediapref.StreamQuality, bool, bool) {
				return mediapref.StreamQuality{Kbps: 17500, FPS: fps}, false, true
			})
			peer := prefPeerInfo(t, ident.PeerInfo{QualityControlV1: true, QualitySettingsV1: true})
			if i%2 == 0 {
				l.applyPeerInfo(peer)
				p.frame(2, 2, []byte{0}, nil) // a damaged frame does not signal readiness
				requireQuietQuality(t, p)
				p.frame(2, 2, make([]byte, 6), nil)
			} else {
				p.frame(2, 2, make([]byte, 6), nil)
				requireQuietQuality(t, p)
				l.applyPeerInfo(peer)
			}
			if len(p.settingsRequests) != 1 || len(p.qualityRequests) != 0 {
				t.Fatal("expected one extended request")
			}
			req := <-p.settingsRequests
			q := &p.model.quality
			if req.ID == 0 || req.Kbps != 17500 || req.FPS != uint32(fps) || req.Color != proto.QualityColorStandard || !q.busy() || q.selected != 8000 || q.appliedFPS != 30 {
				t.Fatalf("queued saved preference changed initial targets: %+v, %+v", req, *q)
			}
			l.applyPeerInfo(peer)
			requireQuietQuality(t, p)
			if err := l.applySettingsResult(req.Marshal()); err != nil {
				t.Fatal(err)
			}
			l.applyPeerInfo(peer)
			p.frame(2, 2, make([]byte, 6), nil)
			requireQuietQuality(t, p)
			if q.desiredKbps != 17500 || q.desiredFPS != fps || q.selected != 17500 || q.appliedFPS != fps || q.busy() {
				t.Fatalf("saved intent and matching ACK: %+v", *q)
			}
		})
	}
}

func TestLiveSavedQualityNoRequestWithoutAuthorityOrOptIn(t *testing.T) {
	for _, tc := range []struct {
		name                                                    string
		view, watch, videoOnly, control, extended, saved, ended bool
		kbps, fps                                               int32
	}{
		{name: "unsaved", control: true, extended: true, kbps: 19000, fps: 90},
		{name: "old host", saved: true, kbps: 19000, fps: 90},
		{name: "extension without control capability", extended: true, saved: true, kbps: 19000, fps: 90},
		{name: "watch window", view: true, watch: true, control: true, extended: true, saved: true, kbps: 19000, fps: 90},
		{name: "wire is watch only", watch: true, control: true, extended: true, saved: true, kbps: 19000, fps: 90},
		{name: "video without control", videoOnly: true, control: true, extended: true, saved: true, kbps: 19000, fps: 90},
		{name: "invalid bitrate", control: true, extended: true, saved: true, kbps: 999, fps: 90},
		{name: "invalid fps", control: true, extended: true, saved: true, kbps: 19000, fps: -1},
		{name: "ended", control: true, extended: true, saved: true, ended: true, kbps: 19000, fps: 90},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := qualityPrefPresenter()
			p.model.ended = tc.ended
			l := &liveLink{presenter: p, watchOnly: tc.watch, videoOnly: tc.videoOnly}
			p.prepareSessionQuality(tc.view, func() (mediapref.StreamQuality, bool, bool) {
				if tc.view {
					t.Fatal("watch window accessed the controller preference")
				}
				return mediapref.StreamQuality{Kbps: tc.kbps, FPS: tc.fps}, !tc.saved, tc.saved
			})
			l.applyPeerInfo(prefPeerInfo(t, ident.PeerInfo{QualityControlV1: tc.control, QualitySettingsV1: tc.extended}))
			p.frame(2, 2, make([]byte, 6), nil)
			requireQuietQuality(t, p)
			q := &p.model.quality
			if q.busy() || q.nextID != 0 || q.selected != 8000 || q.fps != 0 {
				t.Fatalf("gating changed active quality: %+v", *q)
			}
			if (tc.watch || tc.videoOnly || !tc.control || tc.ended) && (p.requestQuality(15000) || p.requestSettings(15000, 144, 0)) {
				t.Fatal("manual control escaped permission/capability gate")
			}
		})
	}
}

func TestLiveSavedQualityLegacyBitrateOnlyAndRetry(t *testing.T) {
	p := qualityPrefPresenter()
	l := &liveLink{presenter: p}
	p.prepareSessionQuality(false, func() (mediapref.StreamQuality, bool, bool) {
		return mediapref.StreamQuality{Kbps: 30000, FPS: 144}, false, true
	})
	peer := prefPeerInfo(t, ident.PeerInfo{QualityControlV1: true})
	l.applyPeerInfo(peer)
	p.frame(2, 2, make([]byte, 6), nil)
	if len(p.qualityRequests) != 1 || len(p.settingsRequests) != 0 {
		t.Fatal("legacy host did not get exactly one bitrate request")
	}
	req := <-p.qualityRequests
	lower := proto.QualityChange{ID: req.ID, Kbps: 6200}
	if err := l.applyQualityResult(lower.Marshal()); err != nil {
		t.Fatal(err)
	}
	q := &p.model.quality
	if q.selected != 6200 || q.applied != 6200 || q.desiredKbps != 30000 || q.desiredFPS != 144 || q.fps != 0 || q.appliedFPS != 30 || !strings.Contains(q.notice, "仅支持码率") {
		t.Fatalf("legacy fallback: %+v", *q)
	}
	l.applyPeerInfo(peer)
	requireQuietQuality(t, p)
	if !p.requestQuality(30000) {
		t.Fatal("manual retry after clamp")
	}
	fresh := <-p.qualityRequests
	if fresh.ID == req.ID {
		t.Fatal("retry reused an ID")
	}
	if err := l.applyQualityResult(req.Marshal()); err != nil || q.pending != fresh || q.selected != 6200 {
		t.Fatalf("late echo acknowledged retry: %v, %+v", err, *q)
	}
	if err := l.applyQualityResult((proto.QualityChange{ID: fresh.ID}).Marshal()); err != nil || q.busy() || q.selected != 6200 || q.appliedFPS != 30 {
		t.Fatalf("rejected V1 result: %v, %+v", err, *q)
	}
}

func TestLiveQualitySettingsBackendEvidence(t *testing.T) {
	p := qualityPrefPresenter()
	l := &liveLink{presenter: p}
	p.model.videoReady = true
	q := &p.model.quality
	q.supported, q.settings = true, true
	if p.requestSettings(18000, 1, 0) || p.requestSettings(18000, 30, 3) {
		t.Fatal("invalid combo queued")
	}
	if !p.requestSettings(30000, 144, proto.QualityColorHDR) {
		t.Fatal("extended request not queued")
	}
	req := <-p.settingsRequests
	if err := l.applyQualityResult((proto.QualityChange{ID: req.ID, Kbps: 30000}).Marshal()); err != nil || q.pendingSettings != req {
		t.Fatal("wrong shape acknowledged extended request")
	}
	for _, bad := range []proto.QualitySettings{
		{ID: req.ID, Kbps: req.Kbps, FPS: 1}, {ID: req.ID, Kbps: req.Kbps, FPS: 144, Color: 3},
	} {
		if err := l.applySettingsResult(bad.Marshal()); err == nil || q.pendingSettings != req || q.selected != 8000 {
			t.Fatal("malformed fields acknowledged request")
		}
	}
	l.noteBitrate([]byte{0}) // truncated legacy telemetry is not a target or a cap
	l.applyPeerInfo(prefPeerInfo(t, ident.PeerInfo{ActiveVideoKbps: 7500, ActiveVideoFPS: 30}))
	if q.applied != 7500 || q.appliedFPS != 30 || q.selected != 8000 || q.pendingSettings != req {
		t.Fatalf("target update settled user intent: %+v", *q)
	}
	lower := proto.QualitySettings{ID: req.ID, Kbps: 6500, FPS: 60, Color: proto.QualityColorStandard}
	if err := l.applySettingsResult(lower.Marshal()); err != nil {
		t.Fatal(err)
	}
	if q.busy() || q.selected != 6500 || q.applied != 6500 || q.fps != 60 || q.appliedFPS != 60 || q.color != 0 || q.desiredKbps != 30000 || q.desiredFPS != 144 || !strings.Contains(q.notice, "下调") || !strings.Contains(q.notice, "NV12") || strings.Contains(q.notice, "中转") {
		t.Fatalf("clamp/fallback evidence: %+v", *q)
	}
	l.noteBitrate(proto.U32(6400))
	if err := l.applySettingsResult(lower.Marshal()); err != nil || q.applied != 6400 || q.selected != 6500 {
		t.Fatal("duplicate replay overwrote later encoder telemetry")
	}
	for _, bad := range []proto.QualitySettings{{Kbps: 0, FPS: 144, Color: 2}, {Kbps: 31000, FPS: 144, Color: 2}, {Kbps: 25000, FPS: 0, Color: 2}} {
		if !p.requestSettings(30000, 144, 2) {
			t.Fatal("retry rejected locally")
		}
		bad.ID = (<-p.settingsRequests).ID
		if err := l.applySettingsResult(bad.Marshal()); err != nil || q.busy() || q.selected != 6500 || q.applied != 6400 || q.fps != 60 || q.appliedFPS != 60 || q.color != 0 || q.notice == "" {
			t.Fatalf("bad result changed confirmed state: %+v, %v, %+v", bad, err, *q)
		}
	}
	if !p.requestSettings(30000, 90, 0) {
		t.Fatal("request before deadline test")
	}
	late := <-p.settingsRequests
	q.deadline = time.Now().Add(-time.Millisecond)
	if err := l.applySettingsResult(late.Marshal()); err != nil || q.busy() || q.selected != 6500 || q.appliedFPS != 60 || !strings.Contains(q.notice, "回执") {
		t.Fatalf("late ACK before sample tick committed: %v, %+v", err, *q)
	}
	for _, actual := range []uint32{90, 0} { // new peer returns cadence; old peer may echo follow=0
		if !p.requestSettings(14000, 0, 0) {
			t.Fatal("follow-host request not queued")
		}
		follow := <-p.settingsRequests
		follow.FPS = actual
		if err := l.applySettingsResult(follow.Marshal()); err != nil || q.fps != 0 || q.appliedFPS != 90 || q.desiredFPS != 0 {
			t.Fatalf("follow option confused with applied cadence: %v, %+v", err, *q)
		}
	}
}

func TestLiveQualityRelayProjectionNeedsBothFacts(t *testing.T) {
	p := qualityPrefPresenter()
	p.model.videoReady = true
	l := &liveLink{desktop: &nat.DesktopPeer{}, presenter: p}
	info := ident.PeerInfo{QualityControlV1: true, QualitySettingsV1: true, RelayMaxKbps: 7500, ActiveVideoKbps: 7000, ActiveVideoFPS: 90, Transport: "UDP relay"}
	l.applyPeerInfo(prefPeerInfo(t, info))
	stats := desktopui.SessionStats{Bitrate: "3.2 Mbps", FPS: "51.5 fps"}
	p.model.stats = stats
	view := desktopui.Session{Stats: stats}
	for _, tc := range []struct {
		route nat.ProbeResult
		cap   int32
	}{
		{nat.ProbeResult{Route: "relay", LocalCandidate: "host", RemoteCandidate: "relay"}, 7500},
		{nat.ProbeResult{Route: "direct", LocalCandidate: "host", RemoteCandidate: "srflx"}, 0},
		{nat.ProbeResult{Route: "relay", LocalCandidate: "host", RemoteCandidate: "host"}, 0},
		{nat.ProbeResult{}, 0},
	} {
		setAccountDesktopRoute(&p.model.conn, tc.route)
		p.model.projectQuality(&view, false)
		if view.RelayMaxKbps != tc.cap || view.QualityAppliedKbps != 7000 || view.QualityAppliedFPS != 90 || view.QualityKbps != 8000 || view.QualityDesiredKbps != 0 || !view.QualitySettings || view.Stats != stats {
			t.Fatalf("route=%+v cap=%d applied=%d/%d selected=%d desired=%d", tc.route, view.RelayMaxKbps, view.QualityAppliedKbps, view.QualityAppliedFPS, view.QualityKbps, view.QualityDesiredKbps)
		}
	}
	setAccountDesktopRoute(&p.model.conn, nat.ProbeResult{Route: "relay", LocalCandidate: "relay", RemoteCandidate: "host"})
	info.RelayMaxKbps, info.ActiveVideoKbps, info.ActiveVideoFPS = 800000, 1, 300
	l.applyPeerInfo(prefPeerInfo(t, info))
	p.model.projectQuality(&view, true)
	if view.RelayMaxKbps != 0 || view.QualityAppliedKbps != 7000 || view.QualityAppliedFPS != 90 || view.QualityControl || view.QualitySettings {
		t.Fatal("invalid declaration or watch permission projected as fact/control")
	}
	l.desktop = nil // LAN peer cannot announce a broker grant, even with a forged Transport field
	info.RelayMaxKbps = 5500
	l.applyPeerInfo(prefPeerInfo(t, info))
	p.model.projectQuality(&view, false)
	if view.RelayMaxKbps != 0 || view.Stats != stats {
		t.Fatal("LAN metadata or measured bytes inferred a server cap")
	}
}

// A consented, in-memory control stream. No profile, network, desktop or codec.
func TestLiveSavedQualityWireRoundTrip(t *testing.T) {
	p := qualityPrefPresenter()
	p.prepareSessionQuality(false, func() (mediapref.StreamQuality, bool, bool) {
		return mediapref.StreamQuality{Kbps: 22500, FPS: 144}, false, true
	})
	client, peer := net.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	l := &liveLink{ctrl: client, presenter: p}
	var wg sync.WaitGroup
	wg.Go(func() { _ = l.sendQualityRequests(ctx) })
	wg.Go(func() { _ = l.readControl() })
	defer func() { cancel(); _ = peer.Close(); _ = client.Close(); wg.Wait() }()
	if err := peer.SetDeadline(time.Now().Add(4 * time.Second)); err != nil {
		t.Fatal(err)
	}
	info := prefPeerInfo(t, ident.PeerInfo{QualityControlV1: true, QualitySettingsV1: true})
	if err := proto.WriteMsg(peer, proto.CtrlPeerInfo, proto.Blob(info)); err != nil {
		t.Fatal(err)
	}
	p.frame(2, 2, make([]byte, 6), nil)
	typ, err := proto.ReadType(peer)
	if err != nil || typ != proto.CtrlQualitySettings {
		t.Fatalf("quality wire type: %d, %v", typ, err)
	}
	b, err := proto.ReadN(peer, proto.QualitySettingsSize)
	if err != nil {
		t.Fatal(err)
	}
	req, err := proto.ParseQualitySettings(b)
	if err != nil || req.Kbps != 22500 || req.FPS != 144 || req.ID == 0 {
		t.Fatalf("wire request: %+v, %v", req, err)
	}
	ack := proto.QualitySettings{ID: req.ID, Kbps: 7500, FPS: 144, Color: proto.QualityColorStandard}
	if err := proto.WriteMsg(peer, proto.CtrlQualityApplied, ack.Marshal()); err != nil {
		t.Fatal(err)
	}
	_ = peer.Close()
	cancel()
	wg.Wait()
	var s desktopui.Session
	p.model.projectQuality(&s, false)
	if s.QualityBusy || s.QualityDesiredKbps != 22500 || s.QualityAppliedKbps != 7500 || s.QualityFPS != 144 || s.QualityAppliedFPS != 144 || s.RelayMaxKbps != 0 {
		t.Fatalf("wire ACK: desired=%d applied=%d fps=%d/%d busy=%v cap=%d", s.QualityDesiredKbps, s.QualityAppliedKbps, s.QualityFPS, s.QualityAppliedFPS, s.QualityBusy, s.RelayMaxKbps)
	}
}
