package main

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"opengv/internal/desktopui"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

func TestLiveQualityPolicyAdmission(t *testing.T) {
	for _, why := range []string{
		"empty", "unknown", "closed", "ended", "no video", "no grant", "no control", "V1",
		"no mailbox", "switching", "saved", "deferred", "bitrate pending", "settings pending",
	} {
		t.Run(why, func(t *testing.T) {
			p := qualityPrefPresenter()
			m, q := &p.model, &p.model.quality
			m.videoReady, q.supported, q.settings = true, true, true
			q.desiredKbps, q.desiredFPS, q.notice = 14000, 90, "manual"
			policy := "Quality"
			switch why {
			case "empty":
				policy = ""
			case "unknown":
				policy = "quality"
			case "closed":
				p.close()
			case "ended":
				m.ended = true
			case "no video":
				m.videoReady = false
			case "no grant":
				q.authorized = false
			case "no control":
				q.supported = false
			case "V1":
				q.settings = false
			case "no mailbox":
				p.settingsRequests = nil
			case "switching":
				m.displayBusy = true
			case "saved":
				q.savedPending = true
			case "deferred":
				q.deferredManual = &liveQualityIntent{kbps: 14000, fps: 90}
			case "bitrate pending":
				q.pending.ID = 1
			case "settings pending":
				q.pendingSettings.ID = 1
			}
			before := *q
			if p.requestAutomaticQuality(policy) || *q != before || p.queued {
				t.Fatal("rejected policy changed the session")
			}
			requireQuietQuality(t, p)
		})
	}
}

func TestLiveQualityPolicyResumeAndManualPriority(t *testing.T) {
	p, l, info := autoSessionFixture()
	var s desktopui.Session
	s.AdaptationPolicy = "Quality"
	p.schedule = func(f func()) { f() } // re-enters the presenter immediately
	p.apply = func(m liveSessionModel, f liveFrame) []byte { m.projectQuality(&s, false); return f.pix }
	reads := 0
	p.readWindowHz = func() uint32 { reads++; return 144 }
	installAutoChoice(p)
	l.applyPeerInfo(prefPeerInfo(t, info))
	initialSyntheticFrame(p)
	p.probeQualityWindow()
	first := takeAutoSettings(t, p)
	if s.AdaptationPolicy != "Balanced" || !p.requestSettings(14000, 60, proto.QualityColorTrue) {
		t.Fatal("default policy or manual override")
	}
	if err := l.applySettingsResult(first.Marshal()); err != nil {
		t.Fatal(err)
	}
	manual := takeAutoSettings(t, p)
	if p.requestAutomaticQuality("Quality") || s.QualityAutomatic {
		t.Fatal("stole an in-flight manual request")
	}
	if err := l.applySettingsResult(manual.Marshal()); err != nil {
		t.Fatal(err)
	}
	q := &p.model.quality
	q.adaptive = adaptiveQuality{topFPS: 30, topRate: 2000, good: 7}
	if !p.requestAutomaticQuality("FrameRate") || q.adaptive != (adaptiveQuality{}) {
		t.Fatal("manual mode did not yield to a fresh recommendation")
	}
	auto := takeAutoSettings(t, p)
	if auto.Kbps != 7500 || auto.FPS != 144 || auto.Color != manual.Color || auto.ID == manual.ID ||
		!s.QualityAutomatic || s.AdaptationPolicy != "FrameRate" || !s.QualityBusy ||
		s.QualityDesiredFPS != 144 || s.QualityFPS != 60 || s.QualityAppliedKbps != 14000 {
		t.Fatalf("recommendation or premature commit: %+v %+v", auto, *q)
	}
	if err := l.applySettingsResult(manual.Marshal()); err != nil || q.pendingSettings != auto {
		t.Fatal("stale manual ACK committed the recommendation")
	}
	if !p.requestSettings(9000, 30, 0) || p.requestAutomaticQuality("Balanced") {
		t.Fatal("automatic request displaced a deferred manual click")
	}
	if err := l.applySettingsResult(auto.Marshal()); err != nil {
		t.Fatal(err)
	}
	last := takeAutoSettings(t, p)
	if last.Kbps != 9000 || last.FPS != 30 || s.QualityAutomatic || reads != 1 {
		t.Fatalf("manual priority or redundant probe: %+v, reads=%d", last, reads)
	}
}

func TestLiveQualityPolicySingleFlight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, l, info := autoSessionFixture()
		l.applyPeerInfo(prefPeerInfo(t, info))
		initialSyntheticFrame(p)
		release := make(chan struct{})
		reads := 0
		p.readWindowHz = func() uint32 {
			reads++
			if reads == 1 {
				<-release
				return 144
			}
			return 60
		}
		// The UI must return and release p.mu even while the OS read is blocked.
		if !p.requestAutomaticQuality("Balanced") {
			t.Fatal("resume rejected")
		}
		synctest.Wait()
		if reads != 1 || !p.requestAutomaticQuality("Quality") || !p.requestSettings(12000, 90, 0) {
			t.Fatal("probe not started or UI blocked")
		}
		manual := takeAutoSettings(t, p)
		if err := l.applySettingsResult(manual.Marshal()); err != nil || !p.requestAutomaticQuality("FrameRate") {
			t.Fatal("cannot resume after manual ACK")
		}
		go p.probeQualityWindow() // sampler races the second UI intent
		synctest.Wait()
		if reads != 1 {
			t.Fatal("concurrent probes")
		}
		requireQuietQuality(t, p)
		close(release)
		synctest.Wait()
		req := takeAutoSettings(t, p)
		if req.Kbps != 3750 || req.FPS != 60 || reads != 2 {
			t.Fatalf("stale window reading or stuck probe: %+v, reads=%d", req, reads)
		}
	})
}

func TestLiveQualityPolicyAlreadyAtTarget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, l, info := autoSessionFixture()
		info.ActiveVideoKbps, info.ActiveVideoFPS = 7500, 144
		l.applyPeerInfo(prefPeerInfo(t, info))
		initialSyntheticFrame(p)
		reads := 0
		p.readWindowHz = func() uint32 { reads++; return 144 }
		for _, policy := range []string{"Balanced", "Balanced", "Quality", "FrameRate"} {
			if !p.requestAutomaticQuality(policy) {
				t.Fatal("policy rejected", policy)
			}
			synctest.Wait()
			p.probeQualityWindow()
			var s desktopui.Session
			p.model.projectQuality(&s, false)
			if !s.QualityAutomatic || s.AdaptationPolicy != policy || s.QualityBusy ||
				s.QualityKbps != 8000 || s.QualityFPS != 0 || s.QualityAppliedKbps != 7500 || reads != 1 {
				t.Fatalf("no-op reopened, reprobed or invented an ACK: %+v, reads=%d", p.model.quality, reads)
			}
			requireQuietQuality(t, p)
		}
	})
}

func TestLiveQualityPolicySwitchCancelsProbe(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, l, info := autoSessionFixture()
		p.model.displays, p.displayRequests = []string{"A", "B"}, make(chan int, 1)
		info.DisplaySwitchV1 = true
		l.applyPeerInfo(prefPeerInfo(t, info))
		initialSyntheticFrame(p)
		release := make(chan struct{})
		reads := 0
		p.readWindowHz = func() uint32 { reads++; <-release; return 144 }
		if !p.requestAutomaticQuality("Balanced") {
			t.Fatal("auto rejected")
		}
		synctest.Wait()
		if reads != 1 || !p.requestDisplay(1) {
			t.Fatal("expected a display switch while reading the window mode")
		}
		p.frame(640, 480, make([]byte, 640*480*3/2), &liveDisplayCommit{index: 1})
		close(release)
		synctest.Wait()
		if !p.requestAutomaticQuality("Quality") {
			t.Fatal("policy switch rejected")
		}
		p.probeQualityWindow()
		synctest.Wait()
		var s desktopui.Session
		p.model.projectQuality(&s, false)
		if s.HostWidth != 640 || s.HostHeight != 480 || s.HostDisplayHz != 0 || p.model.quality.probeReady || reads != 1 {
			t.Fatalf("probe survived the switch or restarted: %+v", p.model.quality)
		}
		requireQuietQuality(t, p)
	})
}

func TestLiveQualityPolicySwitchDisplayDuringManual(t *testing.T) {
	p, l, info := autoSessionFixture()
	p.model.displays, p.model.displayIndex = []string{"A", "B"}, 1
	p.displayRequests = make(chan int, 1)
	info.DisplaySwitchV1 = true
	installAutoChoice(p)
	l.applyPeerInfo(prefPeerInfo(t, info))
	initialSyntheticFrame(p)
	p.probeQualityWindow()
	auto := takeAutoSettings(t, p)
	if auto.FPS != 144 || l.applySettingsResult(auto.Marshal()) != nil || !p.requestSettings(12000, 60, 0) {
		t.Fatal("initial non-primary display")
	}
	manual := takeAutoSettings(t, p)
	if !p.requestDisplay(0) {
		t.Fatal("display switch")
	}
	// Same size, manual transaction outstanding; a delayed PeerInfo still
	// describes the old display, even if it arrives after the first pixels.
	p.frame(1280, 720, make([]byte, 1280*720*3/2), &liveDisplayCommit{index: 0})
	if err := l.applySettingsResult(manual.Marshal()); err != nil {
		t.Fatal(err)
	}
	l.applyPeerInfo(prefPeerInfo(t, info))
	if !p.requestAutomaticQuality("FrameRate") {
		t.Fatal("resume after switch")
	}
	req := takeAutoSettings(t, p)
	var s desktopui.Session
	p.model.projectQuality(&s, false)
	if req.FPS != 30 || req.Kbps != 2500 || s.HostDisplayHz != 0 || strings.Contains(s.QualityAutoReason, "143") {
		t.Fatalf("old display mode reused: %+v, %s", req, s.QualityAutoReason)
	}
}

func TestLiveQualityPolicyWaitsForRelayEvidence(t *testing.T) {
	p, l, info := autoSessionFixture()
	l.desktop = &nat.DesktopPeer{}
	p.model.conn = accountDesktopConnection(nat.ProbeResult{Route: "relay", LocalCandidate: "host", RemoteCandidate: "relay"})
	l.applyPeerInfo(prefPeerInfo(t, info))
	initialSyntheticFrame(p)
	q := &p.model.quality
	q.localHz, q.probeReady = 144, true
	q.desiredKbps, q.desiredFPS = 14000, 90
	if !p.requestAutomaticQuality("Quality") || q.autoDone || q.desiredKbps != 0 || q.desiredFPS != 0 {
		t.Fatal("missing route grant did not suspend recommendation")
	}
	requireQuietQuality(t, p)
	info.RelayMaxKbps = 2100
	l.applyPeerInfo(prefPeerInfo(t, info))
	req := takeAutoSettings(t, p)
	if req.Kbps != 2100 || req.FPS != 30 {
		t.Fatal(req)
	}
}

func adaptivePolicyPresenter(t *testing.T, policy string) *livePresenter {
	t.Helper()
	p, _, _ := autoSessionFixture()
	q := &p.model.quality
	p.model.videoReady, q.supported, q.settings, q.automatic, q.autoDone = true, true, true, true, true
	q.applied, q.appliedFPS = 60000, 144
	if policy != "" && !p.requestAutomaticQuality(policy) {
		t.Fatal("policy rejected", policy)
	}
	return p
}

func TestAdaptivePolicyPressureAndRecovery(t *testing.T) {
	for _, tc := range []struct {
		policy    string
		kbps, fps uint32
	}{
		{"", 51000, 144}, {"Balanced", 51000, 144},
		{"FrameRate", 48000, 144}, {"Quality", 51000, 120},
	} {
		t.Run("policy="+tc.policy, func(t *testing.T) {
			p := adaptivePolicyPresenter(t, tc.policy)
			q := &p.model.quality
			now := time.Now()
			step := func(s qualitySample, n int) {
				for range n {
					now = now.Add(time.Second)
					p.adaptLocked(now, s)
				}
			}
			bad := qualitySample{fps: 140, kbps: 50000, ms: 2, fresh: true, rtt: 160 * time.Millisecond}
			step(bad, 2)
			requireQuietQuality(t, p)
			step(bad, 1)
			cut := takeAutoSettings(t, p)
			if cut.Kbps != tc.kbps || cut.FPS != tc.fps {
				t.Fatal(cut)
			}
			q.acceptSettings(cut)
			good := bad
			good.rtt = 20 * time.Millisecond
			step(qualitySample{}, 4) // cooldown, reset RTT history before the healthy streak
			step(good, 7)
			requireQuietQuality(t, p)
			step(good, 1)
			up := takeAutoSettings(t, p)
			if up.Kbps != tc.kbps*115/100 || up.FPS != tc.fps {
				t.Fatalf("first recovery: %+v", up)
			}
			q.acceptSettings(up)
			before := q.adaptive
			for _, policy := range []string{"Quality", "Balanced", tc.policy} {
				if policy != "" && (!p.requestAutomaticQuality(policy) || q.adaptive != before) {
					t.Fatal("policy switch reset the recovery ceiling or cooldown")
				}
			}
			requireQuietQuality(t, p)
			step(good, 4+8)
			if req := takeAutoSettings(t, p); req.Kbps != 60000 || req.FPS != 144 {
				t.Fatalf("did not recover to negotiated ceiling: %+v", req)
			}
		})
	}
}

func TestAdaptivePolicySafety(t *testing.T) {
	for _, policy := range []string{"FrameRate", "Quality"} {
		for _, kind := range []string{"decode", "drops", "loss"} {
			t.Run(policy+"/"+kind, func(t *testing.T) {
				p := adaptivePolicyPresenter(t, policy)
				q := &p.model.quality
				bad := qualitySample{fps: 140, kbps: 50000, fresh: true, rtt: 160 * time.Millisecond}
				ticks, maxRate, maxFPS := 3, uint32(51000), uint32(120)
				switch kind {
				case "decode":
					bad.ms = 8
				case "drops":
					bad.drops = 1
				case "loss":
					bad.loss = 60
					ticks, maxRate, maxFPS = 2, 46000, 144
				}
				now := time.Now()
				for range ticks {
					now = now.Add(time.Second)
					p.adaptLocked(now, bad)
				}
				cut := takeAutoSettings(t, p)
				if cut.Kbps > maxRate || cut.FPS > maxFPS {
					t.Fatalf("safety cut bypassed: %+v", cut)
				}
				q.acceptSettings(cut)
				p.model.conn.Transport, p.model.conn.ICEPair, q.relayPolicy = "UDP relay", "relay / host", 4200
				p.adaptLocked(now.Add(time.Second), bad)
				if capped := takeAutoSettings(t, p); capped.Kbps != 4200 || capped.FPS != 30 {
					t.Fatalf("route budget bypassed: %+v", capped)
				}
			})
		}
	}
}
