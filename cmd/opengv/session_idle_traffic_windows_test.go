package main

import (
	"testing"
	"testing/synctest"
	"time"

	"opengv/internal/desktopui"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

func TestLiveTrafficIdleAutoQuality(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var advance func(time.Duration) desktopui.SessionStats
		d := decoderSample(4, 4, "system-memory")
		r := startDecodeRig(false, false, false, d.open, func(l *liveLink) {
			l.desktop = &qualitySampleLink{route: nat.ProbeResult{Route: "direct", LocalCandidate: "host", RemoteCandidate: "host"}}
			advance = startLiveTrafficSampler(t, l)
		})
		defer r.cancel()
		l, p := r.link, r.link.presenter
		var lastPixel byte
		p.apply = func(_ liveSessionModel, f liveFrame) []byte {
			if len(f.pix) > 0 {
				lastPixel = f.pix[0]
			}
			return nil
		}
		p.settingsRequests = make(chan proto.QualitySettings, 1)
		p.model.quality = liveQualityState{
			authorized: true, supported: true, settings: true, automatic: true, autoDone: true,
			appliedFPS: 60, applied: 2000,
		}

		var id uint16
		send := func(au []byte) int {
			id++
			packet := liveTestFragment(id, 0, 1, au)
			r.receive(t, packet)
			return len(packet)
		}
		tick := func(rtt time.Duration) desktopui.SessionStats {
			l.pong(time.Now().Add(rtt))
			return advance(time.Second)
		}
		send([]byte{0, 0, 1, 0x65})
		advance(time.Second) // establish the ceiling before the host backs off
		l.noteBitrate(proto.U32(1200))

		const fast = 10 * time.Millisecond
		motion := make([]byte, 1200)
		copy(motion, []byte{0, 0, 1, 0x41})
		active := func() {
			for range 60 {
				send(motion)
			}
			tick(fast)
		}
		for range 7 {
			active() // one good sample short of recovery
		}
		requireQuietQuality(t, p)

		// The sender paces identical repaints and tiny updates. Slow pongs
		// and costly sparse feeds are not saturation; healthy pongs alone
		// during a completely idle minute cannot earn a raise either.
		for _, phase := range []struct {
			fps, seconds int
			rtt          time.Duration
		}{
			{2, 12, 160 * time.Millisecond},
			{5, 12, 160 * time.Millisecond},
			{0, 60, fast},
		} {
			for range phase.seconds {
				for range phase.fps {
					send(motion[:4])
				}
				if phase.fps > 0 {
					// The memory decoder itself consumes no virtual time.
					l.decodeStats.add(0, time.Duration(phase.fps)*20*time.Millisecond)
				}
				tick(phase.rtt)
			}
			requireQuietQuality(t, p)

			// The first changed P picture needs neither an IDR nor another tick.
			before, _ := p.frameCounts()
			d.pix[0]++
			n := send(motion)
			if got, _ := p.frameCounts(); got != before+1 || lastPixel != d.pix[0] {
				t.Fatalf("first P picture after %d fps: submissions %d -> %d, pixel %d, want %d", phase.fps, before, got, lastPixel, d.pix[0])
			}
			if s := tick(fast); s.ReceiveFPS != "1.0 fps" || s.FPS != "1.0 fps" || s.VideoKbps != float64(n)*8/1000 {
				t.Fatalf("resuming from %d fps: received=%s decoded=%s kbps=%g", phase.fps, s.ReceiveFPS, s.FPS, s.VideoKbps)
			}
			requireQuietQuality(t, p)
		}
		for range 7 {
			active()
		}
		requireQuietQuality(t, p)
		active()
		if req := takeAutoSettings(t, p); req.FPS != 60 || req.Kbps <= 1200 || req.Kbps > 2000 {
			t.Fatalf("expected recovery only after sustained motion, got %+v", req)
		}
	})
}
