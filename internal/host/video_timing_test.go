package host

import (
	"encoding/json"
	"testing"
	"time"

	"opengv/internal/ident"
	"opengv/internal/proto"
)

func TestVideoTimingOutputAttribution(t *testing.T) {
	var v videoTiming
	now := time.Now()
	v.capture(1, now)
	v.capture(1, now.Add(3*time.Millisecond)) // same outstanding pixels
	v.capture(2, now.Add(4*time.Millisecond))
	v.written(1, now.Add(5*time.Millisecond), now.Add(6*time.Millisecond))
	v.written(1, now.Add(6*time.Millisecond), now.Add(7*time.Millisecond))
	v.written(2, now.Add(7*time.Millisecond), now.Add(8*time.Millisecond))
	v.written(0, now.Add(8*time.Millisecond), now.Add(9*time.Millisecond))
	v.capture(3, now)
	v.capture(uint64(len(v.captures))+3, now.Add(9*time.Millisecond))
	v.written(3, now.Add(10*time.Millisecond), now.Add(11*time.Millisecond))
	v.written(uint64(len(v.captures))+3, now.Add(11*time.Millisecond), now.Add(12*time.Millisecond))
	v.written(4, now, now.Add(-time.Millisecond))
	v.written(5, now, now.Add(11*time.Second))
	want := []uint32{6000, 0, 4000, 0, 0, 3000}
	if v.n != len(want) {
		t.Fatal(v.n)
	}
	for i, us := range want {
		if got := v.samples[i]; got.total != us || got.write != 1000 {
			t.Fatalf("at %d got %+v want %d", i, got, us)
		}
	}
	v.sample(now.Add(time.Second))
	if v.totalP95 != 0 || v.writeP95 != 0 {
		t.Fatal("sparse measurements shown")
	}
}

func TestVideoTimingWindowAndReceipt(t *testing.T) {
	s, l := remoteProfile(t)
	s.pacing.start(false, false, false)
	now := time.Now()
	v := new(videoTiming)
	s.videoTiming = v
	report := func() ident.PeerInfo {
		t.Helper()
		s.reportEncoder("test")
		msg := l.messages[len(l.messages)-1]
		var pi ident.PeerInfo
		if msg.Type != proto.CtrlPeerInfo || len(msg.Payload) < 4 || json.Unmarshal(msg.Payload[4:], &pi) != nil {
			t.Fatal("missing or invalid report")
		}
		return pi
	}
	for i := 1; i <= 20; i++ {
		at := now.Add(time.Duration(i) * time.Millisecond)
		v.capture(uint64(i), at.Add(-3*time.Millisecond))
		v.written(uint64(i), at, at.Add(time.Duration(i)*time.Microsecond))
	}
	v.sample(now.Add(250 * time.Millisecond))
	if pi := report(); pi.VideoWriteP95US != 0 || pi.CaptureWriteP95US != 0 {
		t.Fatal("unconfirmed rates", pi)
	}
	s.ratesReady = true
	if pi := report(); pi.VideoWriteP95US != 19 || pi.CaptureWriteP95US != 3019 {
		t.Fatal("wrong nearest rank", pi)
	}
	v.sample(now.Add(3*time.Second + time.Millisecond + time.Microsecond))
	if pi := report(); pi.VideoWriteP95US != 0 || pi.CaptureWriteP95US != 0 {
		t.Fatal("stale data", pi)
	}
	for i := range len(v.samples) {
		v.written(0, now, now.Add(time.Duration(i+1)*time.Microsecond))
	}
	v.sample(now.Add(time.Second))
	if pi := report(); pi.VideoWriteP95US != 730 || pi.CaptureWriteP95US != 0 {
		t.Fatal("wrapped or untagged", pi)
	}
	v.capture(2, now)
	s.encoderBoundary()
	if *v != (videoTiming{}) {
		t.Fatal("old timing state survived encoder switch")
	}
	if pi := report(); pi.VideoWriteP95US != 0 || pi.CaptureWriteP95US != 0 {
		t.Fatal("old display shown", pi)
	}
}

func BenchmarkVideoTiming(b *testing.B) {
	var v videoTiming
	now := time.Now()
	i := uint64(0)
	b.ReportAllocs()
	for b.Loop() {
		i++
		now = now.Add(7 * time.Millisecond)
		v.capture(i, now)
		v.written(i, now.Add(250*time.Microsecond), now.Add(time.Duration(300+i%1000)*time.Microsecond))
		if i%144 == 0 {
			v.sample(now.Add(2 * time.Millisecond))
		}
	}
}

func TestVideoTimingFull240FPSAndReset(t *testing.T) {
	s := &session{videoTiming: new(videoTiming)}
	start := time.Now()
	if s.sampleVideoRates(start, 0, 0) {
		t.Fatal("premature reading")
	}
	for i := range 720 {
		d := 100 * time.Microsecond
		if i < 48 {
			d = 2 * time.Millisecond
		}
		now := start.Add(time.Duration(i) * time.Second / 240)
		s.videoTiming.written(0, now, now.Add(d))
	}
	if !s.sampleVideoRates(start.Add(3*time.Second), 720, 720) || s.captureFPS10 != 2400 || s.videoTiming.writeP95 != 2000 {
		t.Fatal("early high tail lost")
	}
	s.encoderBoundary()
	if s.ratesReady || s.captureFPS10 != 0 || s.encodeFPS10 != 0 || s.sampleVideoRates(start.Add(4*time.Second), 780, 780) {
		t.Fatal("previous rates after source change")
	}
	if !s.sampleVideoRates(start.Add(5*time.Second), 810, 809) || s.captureFPS10 != 300 || s.encodeFPS10 != 290 {
		t.Fatal(s.captureFPS10, s.encodeFPS10)
	}
}

func TestPreviewHardwareTailAfterNVFallback(t *testing.T) {
	for _, allowed := range []bool{false, true} {
		var s session
		p := &s.pacing
		p.start(false, !allowed, false)
		p.useNVENC()
		s.nvenc = true
		s.encoderBoundary()
		if p.tracking() {
			t.Fatal("NVENC reconfiguration activated MF policy")
		}
		s.nvenc = false
		s.encoderBoundary()
		p.cached(time.Now())
		if p.tracking() != allowed || p.pending != allowed || p.enabled {
			t.Fatal("wrong fallback eligibility", allowed)
		}
		if allowed {
			if p.latest == p.sourceBase || p.latest == 0 {
				t.Fatal("no tag after fallback")
			}
			p.disable()
			p.choose(time.Now(), true, false, frameDamage{tiny: tinyFixture}, false, false, false)
			if p.tracking() {
				t.Fatal("broken backend automatically retried")
			}
		}
	}
}
