package main

import (
	"context"
	"io"
	"testing"
	"time"
)

func TestAdaptivePressureAndRecovery(t *testing.T) {
	for _, kind := range []string{"decode", "drops", "readback", "loss", "rtt"} {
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
			case "readback":
				bad.readbackBusy = liveDecoderDelays{merged: 13, steady: 13}.readbackBusy(100)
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
			if req.Kbps != 51000 || ((kind == "decode" || kind == "drops" || kind == "readback") != (req.FPS == 120)) {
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
	if len(units) != 2 || (<-units).id != 5 || (<-units).id != 6 || l.queueDrops.Load() != 4 || l.receiver.TakePressureDrops() != 1 || l.lost.Load() != 0 {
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

func TestAdaptiveStartsOnRelay(t *testing.T) {
	for _, tc := range []struct {
		encoder   string
		local     uint32
		fps, rate int32
	}{
		{"H.264 · NVENC", 144, 90, 10000},
		{"H.264 · MF 硬件", 60, 60, 7500},
		{"H.264 · MF 软件", 144, 30, 5000},
		{"H.264 · NVENC", 0, 30, 5000},
	} {
		p, _, _ := autoSessionFixture()
		p.model.videoReady = true
		p.model.conn.Codec, p.model.conn.Transport, p.model.conn.ICEPair = tc.encoder, "UDP relay", "relay / host"
		p.frameW, p.frameH = 1920, 1080
		q := &p.model.quality
		q.negWidth, q.negHeight = p.frameW, p.frameH
		q.automatic, q.supported, q.settings, q.probeReady = true, true, true, true
		q.localHz, q.peerHz, q.relayPolicy = tc.local, 144, 5000
		q.appliedFPS, q.applied = 30, 5000
		p.tryInitialQualityLocked()
		if !q.autoDone || q.busy() || !q.adaptive.initialRelay {
			t.Fatalf("bad starting tier for %s", tc.encoder)
		}
		now := time.Now()
		step := func() {
			now = now.Add(time.Second)
			p.adaptLocked(now, qualitySample{fps: float64(q.appliedFPS), kbps: float64(q.applied) * .9, fresh: true, rtt: 10 * time.Millisecond, ms: 1})
		}
		for range 15 {
			step()
		}
		if q.busy() {
			t.Fatal("relay budget exceeded")
		}
		p.model.conn.Transport, p.model.conn.ICEPair = "UDP P2P", "srflx / host"
		for range 7 {
			step()
		}
		if q.busy() {
			t.Fatal("recovery before stability window")
		}
		for range 95 {
			step()
			if q.busy() {
				req := takeAutoSettings(t, p)
				if int32(req.Kbps) > tc.rate || int32(req.FPS) > tc.fps {
					t.Fatalf("exceeded direct ceiling for %+v: %+v", tc, req)
				}
				q.acceptSettings(req)
			}
		}
		if q.applied != tc.rate || q.appliedFPS != tc.fps {
			t.Fatalf("%+v got %d/%d", tc, q.appliedFPS, q.applied)
		}
	}
}

func TestAdaptiveSparseEvidence(t *testing.T) {
	p, _, _ := autoSessionFixture()
	q := &p.model.quality
	p.model.videoReady = true
	q.automatic, q.autoDone, q.supported, q.settings, q.authorized = true, true, true, true, true
	q.appliedFPS, q.applied = 30, 10000
	now := time.Now()
	step := func(s qualitySample) { now = now.Add(time.Second); p.adaptLocked(now, s) }
	var loss liveFrameLoss
	for range 4 {
		r, n := loss.observe(now, 9, 1)
		step(qualitySample{fps: 9, kbps: 7000, loss: r, lossPending: n == 0, fresh: true, rtt: 10 * time.Millisecond})
	}
	req := takeAutoSettings(t, p)
	if req.Kbps >= 10000 {
		t.Fatal("sparse loss incorrectly treated as healthy", req)
	}
	q.acceptSettings(req)
	for range 16 {
		step(qualitySample{fps: 30, kbps: 7000, lossPending: true, fresh: true, rtt: 10 * time.Millisecond})
	}
	if q.busy() {
		t.Fatal("incomplete loss observations drove recovery")
	}
	step(qualitySample{loss: 100})
	for range 5 {
		step(qualitySample{lossPending: true})
	}
	step(qualitySample{loss: 100})
	if q.busy() {
		t.Fatal("old pressure survived idle window")
	}
}
