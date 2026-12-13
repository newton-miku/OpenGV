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
