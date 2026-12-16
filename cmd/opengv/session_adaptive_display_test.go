package main

import (
	"testing"
	"testing/synctest"
	"time"
)

// The renderer is the limiting stage. Keep both the source and network
// healthy, acknowledge every setting, and track the *applied* cadence.
func TestAdaptivePresentationRetries(t *testing.T) {
	for _, policy := range []string{policyBalanced, policyQuality, policyFrameRate} {
		t.Run(policy, func(t *testing.T) {
			p := adaptivePolicyPresenter(t, policy)
			q := &p.model.quality
			q.appliedFPS, q.applied, q.localHz, q.probeReady = 60, 12000, 60, true
			now := time.Now()
			changes, probes := 0, 0
			play := func(seconds, limit int) {
				for range seconds {
					now = now.Add(time.Second)
					p.adaptLocked(now, qualitySample{
						fps: float64(q.appliedFPS), kbps: float64(q.applied) * .9, ms: 2,
						presentFPS: min(float64(q.appliedFPS), float64(limit)), fresh: true, rtt: 5 * time.Millisecond,
					})
					if q.busy() {
						r := takeAutoSettings(t, p)
						if int32(r.FPS) != q.appliedFPS {
							changes++
							if r.FPS == 60 {
								probes++
							}
						}
						q.acceptSettings(r)
					}
				}
			}
			play(3, 30)
			if q.appliedFPS != 30 || q.applied != 10200 {
				t.Fatalf("first cut: %d/%d", q.appliedFPS, q.applied)
			}
			play(100, 30)
			if changes != 3 || probes != 1 || q.appliedFPS != 30 || q.applied != 12000 {
				t.Fatalf("repeated pressure: switches=%d probes=%d fps=%d bitrate=%d", changes, probes, q.appliedFPS, q.applied)
			}
			play(65, 0)
			if q.appliedFPS != 30 || probes != 1 {
				t.Fatal("a bitrate-only recovery discarded the need for presentation evidence")
			}
			play(95, 60)
			if q.appliedFPS != 60 || q.applied != 12000 || probes != 2 {
				t.Fatalf("did not recover after renderer freed: switches=%d probes=%d fps=%d bitrate=%d", changes, probes, q.appliedFPS, q.applied)
			}
			play(3, 30)
			play(50, 60)
			if q.appliedFPS != 60 || probes != 3 {
				t.Fatalf("carried old penalty through confirmed recovery: %d/%d", q.appliedFPS, probes)
			}
		})
	}
}

func TestAdaptivePresentationBackoff(t *testing.T) {
	var r presentationRetry
	now := time.Now()
	for _, d := range []time.Duration{20, 90, 180, 300, 300} {
		r.failed(now, 60)
		now = now.Add(d * time.Second)
		if r.allows(now.Add(-time.Nanosecond), 60) || !r.allows(now, 60) || !r.allows(now.Add(-time.Second), 30) {
			t.Fatal("unexpected retry limit", d, r)
		}
		for range 7 {
			r.observe(60, 60, 60)
		}
		r.observe(60, 0, 0)
	}
	for range 8 {
		r.observe(60, 60, 51)
	}
	if r != (presentationRetry{}) {
		t.Fatal("stale penalty", r)
	}
}

func TestAdaptivePresentationPathChange(t *testing.T) {
	p := adaptivePolicyPresenter(t, policyBalanced)
	q := &p.model.quality
	q.appliedFPS, q.applied, q.localHz, q.probeReady = 60, 12000, 60, true
	p.model.conn.Transport, p.model.conn.ICEPair = "UDP P2P", "host / host"
	now := time.Now()
	advance := func(n int) {
		for range n {
			now = now.Add(time.Second)
			p.adaptLocked(now, qualitySample{fps: float64(q.appliedFPS), presentFPS: 30, ms: 1, fresh: true, rtt: 5 * time.Millisecond, kbps: 10000})
		}
	}
	advance(3)
	q.acceptSettings(takeAutoSettings(t, p))
	q.adaptive.changePath(qualityDirect)
	advance(19)
	requireQuietQuality(t, p)
	advance(8)
	if r := takeAutoSettings(t, p); r.FPS != 60 {
		t.Fatal(r)
	}
}

func TestAdaptiveSparseDecoderCost(t *testing.T) {
	for _, mode := range []string{"sparse", "minimized", "busy", "loss", "drops"} {
		t.Run(mode, func(t *testing.T) {
			p := adaptivePolicyPresenter(t, policyBalanced)
			s := qualitySample{fps: 12, ms: 8, kbps: 2000, fresh: true, rtt: time.Millisecond}
			switch mode {
			case "minimized":
				p.minimized = true
				s.fps = 120
			case "busy":
				s.ms = 78
			case "loss":
				s.loss = qualityLossHigh
			case "drops":
				s.drops = 2
			}
			now := time.Now()
			for range 5 {
				now = now.Add(time.Second)
				p.adaptLocked(now, s)
			}
			if mode == "sparse" || mode == "minimized" {
				requireQuietQuality(t, p)
			} else if r := takeAutoSettings(t, p); r.Kbps >= 60000 || (mode != "loss" && r.FPS != 120) {
				t.Fatal(r)
			}
		})
	}
}

func TestQualityWindowLostRecoveryACK(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, _ := windowQualityFixture(t, 144)
		q := &p.model.quality
		stableWindow(p, 60)
		p.adaptLocked(time.Now(), qualitySample{})
		q.acceptSettings(takeAutoSettings(t, p))
		p.model.conn.Transport, p.model.conn.ICEPair, q.relayPolicy = "UDP relay", "relay / host", 2000
		p.adaptLocked(time.Now(), qualitySample{})
		q.acceptSettings(takeAutoSettings(t, p))
		p.model.conn.Transport, p.model.conn.ICEPair = "UDP P2P", "host / srflx"
		healthyWindowFrames(p, 8)
		lost := takeAutoSettings(t, p)
		if lost.FPS != 60 || lost.Kbps <= 2000 {
			t.Fatal(lost)
		}
		q.deadline = time.Now().Add(liveQualityTimeout)
		time.Sleep(liveQualityTimeout)
		q.expire(time.Now())
		q.acceptSettings(lost)
		if q.appliedFPS != 30 || q.adaptive.topFPS != 60 || q.adaptive.topRate != 3750 {
			t.Fatalf("late or missing ACK changed direct ceiling: fps=%d target=%d/%d", q.appliedFPS, q.adaptive.topFPS, q.adaptive.topRate)
		}
		healthyWindowFrames(p, 7)
		requireQuietQuality(t, p)
		healthyWindowFrames(p, 1)
		retry := takeAutoSettings(t, p)
		if retry.ID == lost.ID || retry.FPS != lost.FPS || retry.Kbps != lost.Kbps {
			t.Fatal(lost, retry)
		}
		q.acceptSettings(retry)
	})
}
