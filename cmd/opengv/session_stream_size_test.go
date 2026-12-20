package main

import (
	"testing"
	"testing/synctest"
	"time"

	"opengv/internal/desktopui"
	"opengv/internal/ident"
	"opengv/internal/proto"
)

func sizePolicyPresenter() *livePresenter {
	p := qualityPrefPresenter()
	p.displayRequests = make(chan int, 1)
	p.frameW, p.frameH = 1920, 1080
	m, q := &p.model, &p.model.quality
	m.displays = []string{"UHD", "Wide", "FHD"}
	m.videoReady, m.displaySwitchV1 = true, true
	m.conn = desktopui.SessionConnection{Transport: "UDP P2P", ICEPair: "host / srflx", Codec: "H.264 · NVENC"}
	m.stream = streamSizeState{
		enabled: true, windowW: 3840, windowH: 2160,
		sources: []proto.DisplayDesc{
			{Width: 3840, Height: 2160}, {Width: 3440, Height: 1440}, {Width: 1920, Height: 1080},
		},
	}
	q.negWidth, q.negHeight, q.lastDisplay = p.frameW, p.frameH, 1
	q.supported, q.settings, q.probeReady = true, true, true
	q.localHz, q.peerHz, q.applied, q.appliedFPS = 60, 60, 7500, 60
	return p
}

func sizeGoodSample() qualitySample {
	return qualitySample{fresh: true, rtt: 12 * time.Millisecond, fps: 60, kbps: 6500, ms: 2}
}

func sizeTicks(p *livePresenter, now *time.Time, n int, sample qualitySample) {
	for range n {
		*now = now.Add(time.Second)
		p.autoStreamSizeLocked(*now, sample)
	}
}

func requireSizeRequest(t *testing.T, p *livePresenter, tier uint32) {
	t.Helper()
	m := &p.model
	if m.displayBusy || m.stream.pending != tier || len(p.displayRequests) != 1 || <-p.displayRequests != m.displayIndex {
		t.Fatalf("expected one resize to %d on %d, got %+v", tier, m.displayIndex, m.stream)
	}
}

func TestStreamSizeWindowTier(t *testing.T) {
	for _, tc := range []struct {
		sw, sh, ww, wh int
		current, want  uint32
	}{
		{3840, 2160, 1280, 690, 1080, 1080},
		{3840, 2160, 1024, 900, 1080, 720},
		{3840, 2160, 2400, 600, 1080, 720},
		{3840, 2160, 1180, 675, 720, 720},
		{3840, 2160, 1180, 675, 1080, 1080},
		{3840, 2160, 1950, 1100, 1080, 1080},
		{3840, 2160, 1950, 1100, 1440, 1440},
		{3840, 2160, 2560, 1440, 1080, 1440},
		{3840, 2160, 3840, 2160, 1080, proto.StreamNative},
		{7680, 4320, 3840, 2160, 1080, 2160},
		{3440, 1440, 1920, 802, 1080, 1080},
		{5120, 1440, 1920, 540, 1080, 1080},
		{5120, 1440, 2100, 720, 1080, 1440},
		{2048, 1536, 1440, 1080, 1080, 1080},
		{2560, 1600, 1728, 1080, 1080, 1080},
		{1024, 768, 3840, 2160, 1080, proto.StreamNative},
		{3840, 2160, 0, 800, 1080, 0},
		{0, 0, 1600, 900, 1080, 0},
	} {
		for range 2 {
			s := streamSizeState{windowW: tc.ww, windowH: tc.wh,
				sources: []proto.DisplayDesc{{}, {Width: uint32(tc.sw), Height: uint32(tc.sh)}}}
			w, h := proto.FitStream(tc.sw, tc.sh, tc.current)
			if got := s.windowTier(1, w, h); got != tc.want {
				t.Errorf("%+v: got %d", tc, got)
			}
			tc.sw, tc.sh, tc.ww, tc.wh = tc.sh, tc.sw, tc.wh, tc.ww
		}
	}
}

func TestStreamSizeRouteAndPhysicalSource(t *testing.T) {
	for _, tc := range []struct {
		route, pair string
		cap         int32
		want        uint32
	}{
		{"UDP P2P", "host / host", 1500, 1440},
		{"UDP relay", "host / relay", 3999, 720},
		{"UDP relay", "host / relay", 4000, 0},
		{"UDP relay", "host / relay", 12000, 0},
		{"UDP P2P", "relay / host", 1500, 0},
		{"LAN P2P", "", 0, proto.StreamNative},
	} {
		p := sizePolicyPresenter()
		p.model.conn.Transport, p.model.conn.ICEPair, p.model.conn.IPVersion = tc.route, tc.pair, "IPv4"
		p.model.quality.relayPolicy = tc.cap
		now := time.Now()
		sizeTicks(p, &now, 2, sizeGoodSample())
		if p.model.stream.pending != 0 {
			t.Fatal("did not start at 1080p")
		}
		sizeTicks(p, &now, streamSizeGoodWindows-3, sizeGoodSample())
		if tc.want == 1440 && p.model.stream.pending != 0 {
			t.Fatal("direct promotion without sustained evidence")
		}
		sizeTicks(p, &now, 4, sizeGoodSample())
		if p.model.stream.pending != tc.want {
			t.Errorf("%+v: got %+v", tc, p.model.stream)
		}
	}
	p := sizePolicyPresenter()
	p.model.displayIndex = 1
	p.model.conn.Transport, p.model.conn.ICEPair, p.model.conn.IPVersion = "LAN P2P", "", "IPv4"
	p.frameW, p.frameH = 1920, 802
	p.model.stream.windowW, p.model.stream.windowH = 2240, 960
	now := time.Now()
	sizeTicks(p, &now, streamSizeVotes, sizeGoodSample())
	requireSizeRequest(t, p, 1440) // the primary's 16:9 fit would still be 1080p
}

func TestStreamSizePressureAndRecovery(t *testing.T) {
	for _, bad := range []qualitySample{
		{loss: qualityLossElevated}, {drops: 1}, {readbackBusy: true},
		{ms: 16, fps: 45}, {ms: 60, fps: 16},
		{fresh: true, rtt: qualityRTTHigh, fps: 50, kbps: 5000},
	} {
		p := sizePolicyPresenter()
		now := time.Now()
		s := &p.model.stream
		sizeTicks(p, &now, streamSizePoorWindows-1, bad)
		if s.pending != 0 {
			t.Fatal("reacted to a transient", bad)
		}
		sizeTicks(p, &now, 1, bad)
		requireSizeRequest(t, p, 720)
		p.frameW, p.frameH = 1280, 720
		s.finish(true, now)
		sizeTicks(p, &now, 10, bad)
		for _, neutral := range []qualitySample{
			{rtt: time.Second, fresh: true}, {rtt: time.Second, fps: 60, kbps: 5000},
			{fresh: true, fps: 60, kbps: 5000, lossPending: true},
			{fresh: true, fps: 11, kbps: 5500, ms: 20},
			{fresh: true, fps: 60, kbps: 250}, {},
		} {
			sizeTicks(p, &now, streamSizeGoodWindows-1, sizeGoodSample())
			sizeTicks(p, &now, 1, neutral)
			if s.pending != 0 || s.good != 0 || !s.constrained {
				t.Fatalf("recovered using idle or stale evidence: %+v, %+v", neutral, s)
			}
		}
		sizeTicks(p, &now, streamSizeGoodWindows, sizeGoodSample())
		requireSizeRequest(t, p, 1080)
		if !s.constrained || s.manual != 0 {
			t.Fatal("unconfirmed recovery was committed")
		}
		s.finish(true, now)
		if s.constrained || s.good != 0 || s.poor != 0 {
			t.Fatal("confirmed recovery retained old samples")
		}
	}
}

func TestStreamSizeResetAndCooldown(t *testing.T) {
	p := sizePolicyPresenter()
	m := &p.model
	now := time.Now()
	s := &m.stream
	s.windowW, s.windowH = 900, 600
	tick := func(n int) { sizeTicks(p, &now, n, sizeGoodSample()) }
	tick(2)
	p.autoStreamSizeLocked(now.Add(time.Millisecond), sizeGoodSample())
	if s.votes != 2 || s.pending != 0 {
		t.Fatal("double-counted catch-up tick")
	}
	s.moved = now.Add(time.Second)
	tick(1)
	tick(2)
	p.invalidateQualityWindow()
	tick(2)
	now = now.Add(5 * time.Second)
	tick(2)
	m.conn.Transport, m.conn.ICEPair = "UDP relay", "relay / host"
	tick(2)
	p.minimized = true
	tick(1)
	p.minimized = false
	tick(2)
	if s.pending != 0 || s.votes != 2 {
		t.Fatalf("used old votes: %+v", s)
	}
	tick(1)
	requireSizeRequest(t, p, 720)
	s.finish(false, now)
	tick(59)
	if s.pending != 0 {
		t.Fatal("retry storm after refusal")
	}
	tick(3)
	requireSizeRequest(t, p, 720)
}

func TestStreamSizePressureWithoutResize(t *testing.T) {
	p := sizePolicyPresenter()
	m, s := &p.model, &p.model.stream
	now := time.Now()
	direct := m.conn
	m.conn.Transport, m.conn.ICEPair = "UDP relay", "host / relay"
	m.quality.relayPolicy = 2500
	sizeTicks(p, &now, streamSizeVotes-1, sizeGoodSample())
	m.conn = direct
	sizeTicks(p, &now, streamSizeVotes, sizeGoodSample())
	if s.pending != 0 || s.constrained {
		t.Fatal("unconfirmed relay proposal survived the route change", s)
	}

	bad := qualitySample{drops: 1}
	sizeTicks(p, &now, streamSizePoorWindows, bad)
	requireSizeRequest(t, p, 720)
	s.finish(false, now)
	now = now.Add(time.Minute)
	sizeTicks(p, &now, streamSizeGoodWindows-1, sizeGoodSample())
	if s.pending != 0 || s.constrained {
		t.Fatal("refused downgrade retried on a healthy link", s)
	}
	sizeTicks(p, &now, streamSizeVotes, sizeGoodSample())
	requireSizeRequest(t, p, 1440)

	// At the smaller window, both pressure and recovery are local
	// decisions. Neither should depend on another encoder transaction.
	p = sizePolicyPresenter()
	p.frameW, p.frameH = 1280, 720
	s = &p.model.stream
	s.windowW, s.windowH = 960, 540
	sizeTicks(p, &now, streamSizePoorWindows, bad)
	if !s.constrained || s.pending != 0 {
		t.Fatal("missed pressure at 720p", s)
	}
	sizeTicks(p, &now, streamSizeGoodWindows, sizeGoodSample())
	if s.constrained || s.good != 0 || s.pending != 0 {
		t.Fatal("same-size recovery waiting for a nonexistent ACK", s)
	}
	s.windowW, s.windowH, s.moved = 1920, 1080, now
	sizeTicks(p, &now, streamSizeVotes, sizeGoodSample())
	requireSizeRequest(t, p, 1080)
}

func TestStreamSizeManualAcrossDisplays(t *testing.T) {
	p := sizePolicyPresenter()
	m, s := &p.model, &p.model.stream
	m.displayIndex = 2
	p.requestStreamSize(proto.StreamNative)
	if s.manual != proto.StreamNative || s.pending != 0 || len(p.displayRequests) != 0 {
		t.Fatal("same pixels should pin locally without reopening")
	}
	if !p.requestDisplay(0) || <-p.displayRequests != 0 {
		t.Fatal("physical switch refused")
	}
	p.frame(1920, 1080, make([]byte, 1920*1080*3/2), &liveDisplayCommit{index: 0, id: 1})
	now := time.Now()
	sizeTicks(p, &now, 1, qualitySample{})
	requireSizeRequest(t, p, proto.StreamNative)
	s.finish(true, now)
	p.frameW, p.frameH = 3840, 2160
	sizeTicks(p, &now, 50, qualitySample{drops: 2})
	if s.pending != 0 || s.constrained || s.reapply {
		t.Fatal("manual preference overwritten by pressure")
	}
	p.requestStreamSize(720)
	requireSizeRequest(t, p, 720)
	s.finish(false, now)
	if s.manual != proto.StreamNative {
		t.Fatal("rejected request replaced previous selection")
	}
	p.requestStreamSize(0)
	if s.manual != 0 || s.pending != 0 || s.poor != 0 {
		t.Fatal("automatic mode did not start cleanly")
	}
	sizeTicks(p, &now, streamSizeVotes, sizeGoodSample())
	requireSizeRequest(t, p, 1080)
}

func TestStreamSizeAdmissionAndTimeout(t *testing.T) {
	for _, why := range []string{"legacy", "no display protocol", "no pixels", "unauthorized", "switching", "quality", "saved", "deferred", "invalid source", "ended", "closed", "queue full"} {
		p := sizePolicyPresenter()
		m := &p.model
		switch why {
		case "legacy":
			m.stream.enabled = false
		case "no display protocol":
			m.displaySwitchV1 = false
		case "no pixels":
			m.videoReady = false
		case "unauthorized":
			m.quality.authorized = false
		case "switching":
			m.displayBusy = true
		case "quality":
			m.quality.pendingSettings.ID = 1
		case "saved":
			m.quality.savedPending = true
		case "deferred":
			m.quality.deferredManual = &liveQualityIntent{}
		case "invalid source":
			m.stream.sources[0].Width = 123
		case "ended":
			m.ended = true
		case "closed":
			p.closed = true
		case "queue full":
			p.displayRequests <- 1
		}
		now := time.Now()
		sizeTicks(p, &now, 10, qualitySample{drops: 1})
		if p.queueStreamSizeLocked(720, true) || m.stream.pending != 0 || m.stream.manual != 0 || m.stream.poor != 0 {
			t.Fatal(why, m.stream)
		}
	}
	p := sizePolicyPresenter()
	m := &p.model
	if p.queueStreamSizeLocked(721, true) || !p.queueStreamSizeLocked(1080, true) || !p.queueStreamSizeLocked(720, true) {
		t.Fatal("invalid manual tier handling")
	}
	requireSizeRequest(t, p, 720)
	m.quality.pendingSource.id = 4
	m.streamSizeTimedOut()
	l := &liveLink{presenter: p}
	l.applyPeerInfo(prefPeerInfo(t, ident.PeerInfo{DisplaySwitchV1: true, StreamSizeV1: true}))
	if m.ended || m.stream.enabled || !m.stream.timedOut || m.stream.pending != 0 || m.quality.pendingSource.id != 0 ||
		m.stream.manual != 1080 || m.displayNotice == "" || p.queueStreamSizeLocked(720, true) {
		t.Fatal("timeout did not retire only the resize feature", m.stream)
	}
	if !p.requestDisplay(1) {
		t.Fatal("timeout disabled physical display switching")
	}
	m.streamSizeTimedOut()
	if !m.displayBusy {
		t.Fatal("stale timeout cancelled another switch")
	}
}

// Match the heartbeat order, accepting settings between ticks. No capture
// report is required to recover a known mode on the same physical display.
func TestStreamSizeWithAutomaticQuality(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := sizePolicyPresenter()
		m, q := &p.model, &p.model.quality
		q.automatic, q.autoDone = true, true
		tick := func(loss uint32) {
			time.Sleep(time.Second)
			sample := sizeGoodSample()
			sample.loss, sample.kbps, sample.fps = loss, float64(q.applied)*.9, float64(q.appliedFPS)
			p.adaptLocked(time.Now(), sample)
			p.autoStreamSizeLocked(time.Now(), sample)
			if q.busy() {
				if m.stream.pending != 0 {
					t.Fatal("encoder changes overlapped")
				}
				q.acceptSettings(takeAutoSettings(t, p))
			}
		}
		commit := func(id, tier uint32) {
			t.Helper()
			requireSizeRequest(t, p, tier)
			w, h := proto.FitStream(3840, 2160, tier)
			p.frame(w, h, make([]byte, w*h*3/2), &liveDisplayCommit{index: 0, id: id})
			if q.displaySwitched || q.peerHz != 60 || q.sourceID != id {
				t.Fatalf("resize waiting forever for a display report: %+v", q)
			}
		}
		for range 10 {
			tick(qualityLossHigh)
			if m.stream.pending != 0 {
				break
			}
		}
		commit(1, 720)
		m.observeSource(ident.PeerInfo{CaptureDisplay: 1, DisplaySwitchID: 1, DisplayRefreshHz: 0})
		for range 45 {
			tick(0)
			if m.stream.pending != 0 {
				break
			}
		}
		if q.applied != 3750 || q.peerHz != 60 {
			t.Fatal("720p budget or previously confirmed mode lost", q.applied, q.peerHz)
		}
		commit(2, 1080)
		for range 110 {
			tick(0)
			if m.stream.pending != 0 {
				break
			}
		}
		if q.applied != 7500 {
			t.Fatalf("bitrate recovery stuck at %d: %+v", q.applied, q.adaptive)
		}
		commit(3, 1440)
		for range 60 {
			tick(0)
		}
		if m.stream.pending != 0 || q.applied != 12000 {
			t.Fatalf("unstable 2K promotion: %d %+v", q.applied, m.stream)
		}
	})
}
