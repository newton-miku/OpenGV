package main

import (
	"context"
	"io"
	"testing"
	"time"
)

func TestAdaptivePressureAndRecovery(t *testing.T) {
	for _, kind := range []string{"decode", "drops", "loss", "rtt"} {
		t.Run(kind, func(t *testing.T) {
			p, _, _ := autoSessionFixture()
			q := &p.model.quality
			p.model.videoReady = true
			q.automatic, q.autoDone, q.supported, q.settings, q.authorized = true, true, true, true, true
			q.appliedFPS, q.applied = 144, 60000
			now := time.Now()
			bad := qualitySample{fps: 100, kbps: 50000, fresh: true}
			switch kind {
			case "decode":
				bad.ms = 8
			case "drops":
				bad.drops = 2
			case "loss":
				bad.loss = 20
			case "rtt":
				bad.rtt = 160 * time.Millisecond
			}
			step := func(s qualitySample) { now = now.Add(time.Second); p.adaptLocked(now, s) }
			step(bad)
			step(bad)
			if q.busy() {
				t.Fatal("transient")
			}
			step(bad)
			req := takeAutoSettings(t, p)
			if req.Kbps != 51000 || ((kind == "decode" || kind == "drops") != (req.FPS == 120)) {
				t.Fatal(req)
			}
			q.acceptSettings(req)
			for range 10 {
				step(qualitySample{})
			}
			if q.busy() {
				t.Fatal("idle recovery")
			}
			for range 8 {
				step(qualitySample{fps: 110, kbps: 45000, fresh: true, ms: 2})
			}
			req = takeAutoSettings(t, p)
			if req.FPS != 144 || req.Kbps != 58650 {
				t.Fatal(req)
			}
			q.acceptSettings(req)
			q.automatic = false
			for range 15 {
				step(bad)
			}
			if q.busy() {
				t.Fatal("manual override")
			}
		})
	}
}

func TestVideoQueueFreshKey(t *testing.T) {
	l := &liveLink{}
	units := make(chan sessionAccessUnit, 3)
	var id uint16
	read := func(context.Context) ([]byte, error) {
		id++
		if id > 6 {
			return nil, io.EOF
		}
		nal := byte(0x41)
		if id == 5 {
			nal = 0x65
		}
		return liveTestFragment(id, 0, 1, []byte{0, 0, 1, nal}), nil
	}
	_ = l.readVideo(context.Background(), read, units)
	if len(units) != 2 || (<-units).id != 5 || (<-units).id != 6 || l.queueDrops.Load() != 4 || l.lost.Load() != 0 {
		t.Fatal("stale reference chain or local drops recorded as loss")
	}
}

func TestAdaptiveGameLink(t *testing.T) {
	for _, tc := range []struct {
		name       string
		rtts       []int
		throughput float64
		loss       uint32
		want       uint32
	}{
		{"single spike", []int{20, 230, 20, 20, 20, 20}, 30000, 0, 0},
		{"jitter", []int{20, 70, 20, 70, 20, 70, 20}, 50000, 0, 51000},
		{"queue growth", []int{20, 90, 100}, 30000, 0, 39000},
		{"frame loss", []int{20, 20}, 50000, 60, 46000},
		{"idle", []int{20, 200, 210, 200}, 200, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, _, _ := autoSessionFixture()
			q := &p.model.quality
			p.model.videoReady = true
			q.automatic, q.autoDone, q.supported, q.settings, q.authorized = true, true, true, true, true
			q.appliedFPS, q.applied = 144, 60000
			now := time.Now()
			for _, rtt := range tc.rtts {
				now = now.Add(time.Second)
				p.adaptLocked(now, qualitySample{fresh: true, rtt: time.Duration(rtt) * time.Millisecond, kbps: tc.throughput, loss: tc.loss, fps: 140, ms: 2})
			}
			if tc.want == 0 {
				if q.busy() {
					t.Fatal("unnecessary rate change")
				}
				return
			}
			req := takeAutoSettings(t, p)
			if req.Kbps != tc.want || req.FPS != 144 {
				t.Fatal(req)
			}
		})
	}
}

func TestAdaptiveRecoveryCeiling(t *testing.T) {
	p, _, _ := autoSessionFixture()
	q := &p.model.quality
	p.model.videoReady = true
	q.automatic, q.autoDone, q.supported, q.settings, q.authorized = true, true, true, true, true
	q.appliedFPS, q.applied = 60, 12000
	now := time.Now()
	step := func(ms float64, n int) {
		for range n {
			now = now.Add(time.Second)
			p.adaptLocked(now, qualitySample{fps: 30, kbps: 7000, fresh: true, rtt: 20 * time.Millisecond, ms: ms})
		}
	}
	step(18, 3)
	cut := takeAutoSettings(t, p)
	if cut.FPS != 30 {
		t.Fatal(cut)
	}
	q.acceptSettings(cut)
	step(18, 12)
	safe := takeAutoSettings(t, p)
	if safe.FPS != 30 || safe.Kbps <= cut.Kbps {
		t.Fatal("decoder oscillation", safe)
	}
	q.acceptSettings(safe)
	p.model.conn.Transport = "UDP relay"
	p.model.conn.ICEPair = "relay / host"
	q.relayPolicy = 8000
	step(18, 1)
	capped := takeAutoSettings(t, p)
	if capped.Kbps != 8000 {
		t.Fatal(capped)
	}
	q.acceptSettings(capped)
	p.model.conn.Transport = "UDP P2P"
	p.model.conn.ICEPair = "host / host"
	step(2, 8)
	up := takeAutoSettings(t, p)
	if up.FPS != 60 || up.Kbps != 9200 {
		t.Fatal("relay cap persisted on direct path", up)
	}
}

func TestAdaptivePathBudget(t *testing.T) {
	p, _, _ := autoSessionFixture()
	q := &p.model.quality
	p.model.videoReady = true
	q.automatic, q.autoDone, q.supported, q.settings, q.authorized = true, true, true, true, true
	q.appliedFPS, q.applied = 144, 60000
	now := time.Now()
	p.adaptLocked(now, qualitySample{})
	p.model.conn.Transport, p.model.conn.ICEPair = "UDP P2P", "host / host"
	p.adaptLocked(now, qualitySample{})
	direct := takeAutoSettings(t, p)
	if direct.FPS != 90 || direct.Kbps != 20000 {
		t.Fatal(direct)
	}
	q.acceptSettings(direct)
	q.negWidth, q.negHeight = 3840, 2160
	p.adaptLocked(now, qualitySample{})
	uhd := takeAutoSettings(t, p)
	if uhd.FPS != 60 || uhd.Kbps != 20000 {
		t.Fatal(uhd)
	}
	q.acceptSettings(uhd)
	p.model.conn.Transport, p.model.conn.ICEPair = "UDP relay", "relay / host"
	q.relayPolicy = 0
	p.adaptLocked(now, qualitySample{})
	if q.busy() {
		t.Fatal("unknown relay budget")
	}
	q.relayPolicy = 15000
	p.adaptLocked(now, qualitySample{})
	relay := takeAutoSettings(t, p)
	if relay.FPS != 30 || relay.Kbps != 12000 {
		t.Fatal(relay)
	}
	q.acceptSettings(relay)
	q.relayPolicy = 6000
	p.adaptLocked(now, qualitySample{})
	if req := takeAutoSettings(t, p); req.Kbps != 6000 {
		t.Fatal(req)
	}
}
