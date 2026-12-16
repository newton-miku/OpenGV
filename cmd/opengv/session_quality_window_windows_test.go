package main

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"opengv/internal/desktopui"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

// Use the real preferences, peer observation, first frame, request and
// acknowledgment path. Only the display reading and media are synthetic.
func windowQualityFixture(t *testing.T, hz uint32) (*livePresenter, *liveLink) {
	t.Helper()
	p, l, info := autoSessionFixture()
	installAutoChoice(p)
	l.applyPeerInfo(prefPeerInfo(t, info))
	initialSyntheticFrame(p)
	p.readWindowHz = func() uint32 { return hz }
	p.probeQualityWindow()
	req := takeAutoSettings(t, p)
	if err := l.applySettingsResult(req.Marshal()); err != nil {
		t.Fatal(err)
	}
	return p, l
}

func stableWindow(p *livePresenter, hz uint32) {
	p.readWindowHz = func() uint32 { return hz }
	p.invalidateQualityWindow()
	for range 2 {
		time.Sleep(qualityWindowSettle)
		p.probeQualityWindow()
	}
}

func healthyWindowFrames(p *livePresenter, n int) {
	for range n {
		time.Sleep(time.Second)
		q := &p.model.quality
		p.adaptLocked(time.Now(), qualitySample{fresh: true, rtt: 9 * time.Millisecond, fps: float64(q.appliedFPS), kbps: float64(q.applied) * .9, ms: 1})
	}
}

func TestQualityWindowMoveAndReturn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, l := windowQualityFixture(t, 144)
		q := &p.model.quality
		reads := 0
		p.readWindowHz = func() uint32 { reads++; return 59 }
		for range 18 {
			p.invalidateQualityWindow()
			time.Sleep(100 * time.Millisecond)
			p.scheduleWindowProbe()
			synctest.Wait()
		}
		if reads != 0 {
			t.Fatal("read during drag")
		}
		time.Sleep(qualityWindowSettle)
		p.scheduleWindowProbe()
		synctest.Wait()
		p.adaptLocked(time.Now(), qualitySample{})
		requireQuietQuality(t, p)
		if reads != 1 || q.localHz != 144 {
			t.Fatal("unconfirmed change", reads, q.localHz)
		}
		p.readWindowHz = func() uint32 { reads++; return 60 }
		time.Sleep(qualityWindowSettle)
		p.scheduleWindowProbe()
		synctest.Wait()
		p.adaptLocked(time.Now(), qualitySample{})
		cut := takeAutoSettings(t, p)
		if cut.FPS != 60 || cut.Kbps != 3750 || q.appliedFPS != 144 || reads != 2 || !strings.Contains(q.autoReason, "60 Hz") {
			t.Fatalf("down: %+v reads=%d %+v", cut, reads, q)
		}
		if err := l.applySettingsResult(cut.Marshal()); err != nil {
			t.Fatal(err)
		}
		stableWindow(p, 59) // rounding tolerance, no reopen
		healthyWindowFrames(p, 12)
		requireQuietQuality(t, p)
		stableWindow(p, 144)
		healthyWindowFrames(p, 7)
		requireQuietQuality(t, p)
		healthyWindowFrames(p, 1)
		rise := takeAutoSettings(t, p)
		if rise.FPS != 90 || rise.Kbps != 4312 || q.appliedFPS != 60 {
			t.Fatalf("recovery skipped tier: %+v", rise)
		}
		q.acceptSettings(rise)
		for range 75 {
			healthyWindowFrames(p, 1)
			if q.busy() {
				r := takeAutoSettings(t, p)
				if r.FPS > 144 || r.Kbps > 7500 {
					t.Fatalf("above target: %+v", r)
				}
				q.acceptSettings(r)
			}
		}
		if q.appliedFPS != 144 || q.applied != 7500 {
			t.Fatalf("stuck after move: %+v", q)
		}
	})
}

func TestQualityWindowNoReopen(t *testing.T) {
	for _, mode := range []string{"same tier", "transient zero", "unstable", "minimize", "unavailable", "below tier", "remote switched", "manual", "viewer", "timeout", "rejected", "lower ack"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p, _ := windowQualityFixture(t, 144)
				q := &p.model.quality
				switch mode {
				case "same tier":
					stableWindow(p, 143)
				case "transient zero", "unavailable":
					count := 0
					p.readWindowHz = func() uint32 {
						count++
						if count == 1 || mode == "unavailable" {
							return 0
						}
						return 144
					}
					p.invalidateQualityWindow()
					for range 20 {
						time.Sleep(time.Second)
						p.probeQualityWindow()
						if q.localHz != 144 {
							t.Fatal("invalid mode displaced evidence")
						}
					}
					if mode == "unavailable" && count != 4 || mode == "transient zero" && count != 2 {
						t.Fatal("unexpected retry count", count)
					}
				case "unstable":
					p.invalidateQualityWindow()
					for _, hz := range []uint32{60, 90, 59, 143} {
						p.readWindowHz = func() uint32 { return hz }
						time.Sleep(time.Second)
						p.probeQualityWindow()
						p.adaptLocked(time.Now(), qualitySample{})
					}
				case "minimize", "viewer", "manual", "remote switched":
					switch mode {
					case "minimize":
						p.setMinimized(true)
					case "viewer":
						q.authorized = false
					case "manual":
						if !p.requestSettings(7500, 144, 0) {
							t.Fatal("manual refused")
						}
						q.acceptSettings(takeAutoSettings(t, p))
					case "remote switched":
						q.observeDisplay(1, 1280, 720)
					}
					p.readWindowHz = func() uint32 { t.Fatal("unexpected window read"); return 60 }
					p.invalidateQualityWindow()
					time.Sleep(time.Second)
					p.probeQualityWindow()
				case "below tier":
					stableWindow(p, 24)
				default:
					stableWindow(p, 60)
					p.adaptLocked(time.Now(), qualitySample{})
					r := takeAutoSettings(t, p)
					switch mode {
					case "timeout":
						q.deadline = time.Now()
						q.expire(time.Now())
					case "rejected":
						r.Kbps = 0
						q.acceptSettings(r)
					case "lower ack":
						r.FPS, r.Kbps = 30, 2000
						q.acceptSettings(r)
					}
				}
				healthyWindowFrames(p, 36)
				requireQuietQuality(t, p)
			})
		})
	}
}

func TestQualityWindowRecoveryAck(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, _ := windowQualityFixture(t, 60)
		q := &p.model.quality
		stableWindow(p, 144)
		healthyWindowFrames(p, 8)
		r := takeAutoSettings(t, p)
		if r.FPS != 90 {
			t.Fatal(r)
		}
		r.Kbps, r.FPS = 3750, 60
		q.acceptSettings(r)
		healthyWindowFrames(p, 36)
		requireQuietQuality(t, p)
	})
}

func TestQualityWindowRouteBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, _ := windowQualityFixture(t, 144)
		q := &p.model.quality
		p.adaptLocked(time.Now(), qualitySample{})
		p.model.conn.Transport, p.model.conn.ICEPair = "UDP relay", "relay / host"
		stableWindow(p, 60)
		p.adaptLocked(time.Now(), qualitySample{})
		requireQuietQuality(t, p)
		q.relayPolicy = 2000
		p.adaptLocked(time.Now(), qualitySample{})
		r := takeAutoSettings(t, p)
		if r.FPS != 30 || r.Kbps != 2000 {
			t.Fatal("missed relay ceiling", r)
		}
		q.acceptSettings(r)
		healthyWindowFrames(p, 15)
		requireQuietQuality(t, p)
		p.model.conn.Transport, p.model.conn.ICEPair = "UDP P2P", "host / srflx"
		healthyWindowFrames(p, 7)
		requireQuietQuality(t, p)
		healthyWindowFrames(p, 1)
		r = takeAutoSettings(t, p)
		if r.FPS != 60 || q.adaptive.topFPS != 60 || q.adaptive.topRate != 3750 || r.Kbps > 3750 {
			t.Fatalf("stale display / budget: %+v %+v", r, q.adaptive)
		}
		q.acceptSettings(r)
		// A tighter TURN policy still applies inside the cooldown.
		q.relayPolicy = 1200
		p.model.conn.Transport, p.model.conn.ICEPair = "UDP relay", "relay / host"
		p.adaptLocked(time.Now(), qualitySample{})
		r = takeAutoSettings(t, p)
		if r.Kbps != 1200 || r.FPS != 30 {
			t.Fatal("old window blocked route cap", r)
		}
	})
}

func TestQualityWindowSamplerNotBlocked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, l, info := autoSessionFixture()
		installAutoChoice(p)
		route := nat.ProbeResult{Route: "direct", LocalCandidate: "host", RemoteCandidate: "host"}
		l.desktop = &qualitySampleLink{route: route}
		p.model.conn = accountDesktopConnection(route)
		l.applyPeerInfo(prefPeerInfo(t, info))
		initialSyntheticFrame(p)
		release := make(chan struct{})
		reads := 0
		p.readWindowHz = func() uint32 { reads++; <-release; return 144 }
		ctx, cancel := context.WithCancel(t.Context())
		l.desktopCtx, l.started = ctx, time.Now()
		done := make(chan error, 1)
		go func() { done <- l.sample(ctx, nil) }()
		synctest.Wait()
		time.Sleep(4 * time.Second)
		synctest.Wait()
		if reads != 1 || p.model.stats.Duration != "00:00:04" {
			t.Errorf("sampler blocked or duplicate probe: %d %q", reads, p.model.stats.Duration)
		}
		cancel()
		synctest.Wait()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		default:
			t.Error("probe held up shutdown")
		}
		p.close()
		close(release)
		synctest.Wait()
		requireQuietQuality(t, p)
	})
}

func TestQualityWindowLateResult(t *testing.T) {
	for _, op := range []string{"move", "minimize", "manual", "expired", "switch"} {
		t.Run(op, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p, _ := windowQualityFixture(t, 144)
				p.invalidateQualityWindow()
				time.Sleep(time.Second)
				release := make(chan struct{})
				p.readWindowHz = func() uint32 { <-release; return 60 }
				p.scheduleWindowProbe()
				synctest.Wait()
				switch op {
				case "move":
					p.invalidateQualityWindow()
				case "minimize":
					p.setMinimized(true)
					p.setMinimized(false)
				case "manual":
					p.requestSettings(12000, 120, proto.QualityColorStandard)
				case "expired":
					time.Sleep(3 * time.Second)
				case "switch":
					p.model.quality.observeDisplay(1, 1280, 720)
				}
				close(release)
				synctest.Wait()
				q := &p.model.quality
				if q.probeStarted || q.localHz != 144 || q.window.candidate != 0 || q.window.retarget {
					t.Fatalf("used late display: %+v", q)
				}
				if op == "manual" {
					if r := takeAutoSettings(t, p); r.FPS != 120 || q.automatic {
						t.Fatal(r)
					}
				}
				requireQuietQuality(t, p)
			})
		})
	}
}

func TestQualityWindowEvidence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, _ := windowQualityFixture(t, 144)
		var s desktopui.Session
		assertHz := func(want uint32) {
			t.Helper()
			p.model.projectQuality(&s, false)
			if s.LocalDisplayHz != want {
				t.Fatalf("got %d Hz with %q, want %d", s.LocalDisplayHz, s.QualityAutoReason, want)
			}
		}
		assertHz(144)
		p.invalidateQualityWindow()
		assertHz(0)
		p.readWindowHz = func() uint32 { return 60 }
		time.Sleep(time.Second)
		p.probeQualityWindow()
		assertHz(0)
		time.Sleep(time.Second)
		p.probeQualityWindow()
		assertHz(60)
		p.model.projectQuality(&s, true)
		if s.LocalDisplayHz != 0 || s.QualityAutoReason != "" {
			t.Fatal("watch exposed old controller evidence")
		}
		p.model.ended = true
		assertHz(0)
	})
}

func TestQualityWindowReenableAfterMove(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, _ := windowQualityFixture(t, 144)
		q := &p.model.quality
		if !p.requestSettings(9800, 90, 0) {
			t.Fatal("manual")
		}
		q.acceptSettings(takeAutoSettings(t, p))
		p.invalidateQualityWindow()
		reads := 0
		p.readWindowHz = func() uint32 { reads++; return 60 }
		healthyWindowFrames(p, 10)
		p.probeQualityWindow()
		if reads != 0 {
			t.Fatal("read in manual mode")
		}
		if !p.requestAutomaticQuality(policyBalanced) {
			t.Fatal("resume")
		}
		synctest.Wait()
		if r := takeAutoSettings(t, p); r.FPS != 60 || r.Kbps != 3750 || reads != 1 {
			t.Fatal("reused old window on resume", r, reads)
		}
	})
}
