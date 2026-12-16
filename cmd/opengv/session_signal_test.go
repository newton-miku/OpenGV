package main

import (
	"bytes"
	"context"
	"testing"
	"testing/synctest"
	"time"

	"opengv/internal/desktopui"
	"opengv/internal/frameclock"
	"opengv/internal/ident"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

func TestLiveSignalReadings(t *testing.T) {
	for _, tt := range []struct {
		rtt    int
		fresh  bool
		loss   uint32
		frames uint64
		want   desktopui.NetworkSignal
	}{
		{0, false, 0, 0, desktopui.SignalUnknown},
		{0, true, 0, 30, desktopui.SignalLowDelay},
		{79, true, 14, 120, desktopui.SignalLowDelay},
		{80, true, 0, 60, desktopui.SignalElevatedDelay},
		{140, true, 20, 60, desktopui.SignalHighDelay},
		{18, true, 15, 144, desktopui.SignalFrameLoss},
		{18, true, 50, 60, desktopui.SignalHighFrameLoss},
		{240, false, 0, 120, desktopui.SignalUnknown},
		{80, false, 500, 2, desktopui.SignalUnknown},
		{80, false, 50, 100, desktopui.SignalHighFrameLoss},
	} {
		q := qualitySample{rtt: time.Duration(tt.rtt) * time.Millisecond, loss: tt.loss, fresh: tt.fresh}
		if got := q.signal(tt.frames); got != tt.want {
			t.Fatalf("%+v got %d", tt, got)
		}
	}
	if a, b := liveInputReadings(time.Millisecond, 2*time.Millisecond, 19); a != "" || b != "" {
		t.Fatal("too few valid samples", a, b)
	}
	if a, b := liveInputReadings(time.Microsecond, 2340*time.Microsecond, 20); a != "<0.01 ms" || b != "2.34 ms" {
		t.Fatal(a, b)
	}
}

func TestLiveSignalPathChange(t *testing.T) {
	now := time.Now()
	old := nat.ProbeResult{Route: "direct", LocalCandidate: "host", RemoteCandidate: "srflx", AddressFamily: "IPv4"}
	next := old
	next.AddressFamily = "IPv6"
	l := liveLink{lastPong: now, rtt: 9 * time.Millisecond, pendingPing: now, pingStart: now}
	m := liveSessionModel{conn: accountDesktopConnection(old)}
	m.stats = desktopui.SessionStats{RTT: "9 ms", Loss: "1.0%", Network: desktopui.SignalLowDelay, Bitrate: "19.0 Mbps", FPS: "120 fps"}
	m.quality.adaptive = adaptiveQuality{topFPS: 120, topRate: 30000, route: qualityDirect, bad: 2, base: 5 * time.Millisecond, throughput: 18000}
	m.quality.window.adjusting = true
	s := qualitySample{fresh: true, rtt: l.rtt, kbps: 19000, loss: 10}
	if l.refreshDesktopPath(&m, old, false, &s) || !s.fresh || m.quality.adaptive.bad != 2 || !m.quality.window.adjusting {
		t.Fatal("stable path was reset")
	}
	if !l.refreshDesktopPath(&m, next, false, &s) || s != (qualitySample{}) || m.conn.IPVersion != "IPv6" ||
		m.stats.Network != desktopui.SignalUnknown || m.stats.RTT != "" || m.stats.Loss != "" || m.stats.Bitrate != "" || m.stats.FPS != "120 fps" ||
		m.quality.window.adjusting || m.quality.adaptive != (adaptiveQuality{topFPS: 120, topRate: 30000, route: qualityDirect}) {
		t.Fatal("old-path sample survived", s, m.stats, m.quality.adaptive)
	}
	if _, _, fresh, err := l.measureRTT(now.Add(time.Millisecond)); fresh || err != nil {
		t.Fatal("previous ping reused", fresh, err)
	}
	l.pong(now.Add(25 * time.Millisecond))
	if !l.pendingPing.IsZero() || !l.pingStart.IsZero() || !l.lastPong.IsZero() || l.rtt != 0 || l.discardPong {
		t.Fatal("late pong rated new path")
	}
	l.pendingPing = now.Add(time.Second)
	l.pong(l.pendingPing.Add(65 * time.Millisecond))
	if l.rtt != 65*time.Millisecond || l.lastPong.IsZero() {
		t.Fatal("new ping dropped")
	}
	l.pendingPing = now.Add(2 * time.Second)
	l.refreshDesktopPath(&m, nat.ProbeResult{}, false, &s)
	m.stats.RTTTrend = desktopui.RTTTrend{Valid: 1 << 29}
	if l.refreshDesktopPath(&m, nat.ProbeResult{}, false, &s) || m.stats.RTTTrend != (desktopui.RTTTrend{}) {
		t.Fatal("unavailable path retained a new reading")
	}
	if _, _, _, err := l.measureRTT(now.Add(18 * time.Second)); err == nil {
		t.Fatal("path change bypassed disconnect deadline")
	}
}

func TestLiveSignalVideoHostTimings(t *testing.T) {
	p := qualityPrefPresenter()
	l := &liveLink{presenter: p}
	pi := ident.PeerInfo{VideoRatesV1: true, CaptureFPS10: 1440, EncodeFPS10: 1340, VideoWriteP95US: 5, CaptureWriteP95US: 6157}
	l.applyPeerInfo(prefPeerInfo(t, pi))
	m := &p.model
	var dst desktopui.SessionStats
	m.copyHostReadings(&dst, m.ratesAt.Add(2*time.Second))
	if dst.CaptureFPS != "144.0" || dst.EncodeFPS != "134.0 fps" || dst.VideoWriteP95 != "<0.01 ms" || dst.CaptureWriteP95 != "6.16 ms" {
		t.Fatalf("valid timings missing: %+v", dst)
	}
	dst = desktopui.SessionStats{}
	m.copyHostReadings(&dst, m.ratesAt.Add(3*time.Second))
	if dst.CaptureFPS != "" || dst.EncodeFPS != "" || dst.VideoWriteP95 != "" || dst.CaptureWriteP95 != "" {
		t.Fatal("expired", dst)
	}
	pi.VideoWriteP95US = 10_000_001
	l.applyPeerInfo(prefPeerInfo(t, pi))
	if m.stats.CaptureFPS == "" || m.stats.VideoWriteP95 != "" || m.stats.CaptureWriteP95 != "" {
		t.Fatal("invalid timings", m.stats)
	}
	pi.CaptureFPS10 = ^uint32(0)
	pi.VideoWriteP95US = 500
	l.applyPeerInfo(prefPeerInfo(t, pi))
	if !m.ratesAt.IsZero() || m.stats.VideoWriteP95 != "" || m.stats.CaptureFPS != "" {
		t.Fatal("implausible rate accepted", m.stats)
	}
	pi.CaptureFPS10 = 1200
	l.applyPeerInfo(prefPeerInfo(t, pi))
	l.applyPeerInfo([]byte("{}"))
	if !m.ratesAt.IsZero() || m.stats.CaptureFPS != "" || m.stats.VideoWriteP95 != "" || m.stats.CaptureWriteP95 != "" {
		t.Fatal("missing telemetry retained", m.stats)
	}
}

func TestLiveSignalOnePongOneObservation(t *testing.T) {
	now := time.Now()
	l := &liveLink{ctrl: &decodeWire{}, pendingPing: now.Add(-160 * time.Millisecond)}
	l.pong(now)
	for i := 0; i < 5; i++ {
		rtt, valid, fresh, err := l.measureRTT(now.Add(time.Duration(i) * time.Second))
		if err != nil || rtt != 160*time.Millisecond || valid != (i <= 3) || fresh != (i == 0) {
			t.Fatalf("i=%d got %s %t %t %v", i, rtt, valid, fresh, err)
		}
	}
	var w liveFrameLoss
	if _, n := w.observe(now, 9, 1); n != 0 {
		t.Fatal("sparse update treated as sustained pressure")
	}
	if loss, n := w.observe(now.Add(time.Second), 10, 0); n != 20 || loss != 50 {
		t.Fatal(n, loss)
	}
	if _, n := w.observe(now.Add(2*time.Second), 1, 3); n != 0 {
		t.Fatal("consumed window reused")
	}
	if loss, n := w.observe(now.Add(6*time.Second), 30, 0); n != 30 || loss != 0 {
		t.Fatal("stale measurements", n, loss)
	}
}

type liveSignalDelayedWire struct {
	decodeWire
	start  chan struct{}
	delays []time.Duration
}

func (w *liveSignalDelayedWire) Write(p []byte) (int, error) {
	if w.start != nil {
		close(w.start)
		w.start = nil
	}
	if len(w.delays) != 0 {
		time.Sleep(w.delays[0])
		w.delays = w.delays[1:]
	}
	return w.decodeWire.Write(p)
}

func TestLiveSignalSampleAfterBlockedHeartbeat(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		p := &livePresenter{schedule: func(f func()) { f() }, apply: func(liveSessionModel, liveFrame) []byte { return nil }}
		start := make(chan struct{})
		w := &liveSignalDelayedWire{start: start, delays: []time.Duration{500 * time.Millisecond}}
		l := &liveLink{ctrl: w, presenter: p, watchOnly: true, started: time.Now()}
		go func() { _ = l.sample(ctx, nil) }()
		l.decodeStats.add(60, 60*time.Millisecond)
		<-start
		l.decodeStats.add(30, 30*time.Millisecond)
		time.Sleep(500 * time.Millisecond)
		synctest.Wait()
		if got := decoderModel(p).stats.FPS; got != "60.0 fps" {
			t.Fatal("sample included frames but not writer wait", got)
		}
		l.decodeStats.add(30, 30*time.Millisecond)
		time.Sleep(500 * time.Millisecond)
		synctest.Wait()
		if got := decoderModel(p).stats.FPS; got != "60.0 fps" {
			t.Fatal("next window compressed", got)
		}
	})
}

func TestLiveSignalImplausibleRefresh(t *testing.T) {
	for _, hz := range []uint32{1, 23, 1001, ^uint32(0)} {
		p, l, info := autoSessionFixture()
		info.DisplayRefreshHz = hz
		l.applyPeerInfo(prefPeerInfo(t, info))
		if p.model.quality.peerHz != 0 {
			t.Fatalf("implausible display hint %d retained", hz)
		}
	}
}

func TestLiveSignalSparseReports(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		w := &decodeWire{}
		p := &livePresenter{schedule: func(f func()) { f() }, apply: func(liveSessionModel, liveFrame) []byte { return nil }}
		l := &liveLink{ctrl: w, presenter: p, started: time.Now()}
		go func() { _ = l.sample(ctx, nil) }()
		synctest.Wait()
		for range 4 {
			l.completed.Add(9)
			l.lost.Add(1)
			l.decodeStats.add(9, 72*time.Millisecond)
			time.Sleep(time.Second)
			synctest.Wait()
			l.pong(time.Now())
			if got := decoderModel(p).stats.DecodeMS; got != "8.00 ms" {
				t.Fatal("wrong per-output decode time", got)
			}
		}
		r := bytes.NewReader(w.snapshot())
		for i := 1; i <= 4; i++ {
			if typ, err := proto.ReadType(r); err != nil || typ != proto.CtrlPing {
				t.Fatal(i, typ, err)
			}
			if i%2 == 0 {
				if typ, err := proto.ReadType(r); err != nil || typ != proto.CtrlStats {
					t.Fatal(i, typ, err)
				}
				b, err := proto.ReadN(r, 20)
				if err != nil {
					t.Fatal(err)
				}
				if st, err := proto.ParseStats(b); err != nil || st.LossMilliPercent != 100 {
					t.Fatal(i, st, err)
				}
			}
		}
		if r.Len() != 0 {
			t.Fatal("unexpected stats", r.Len())
		}
	})
}

func TestLiveSignalHeartbeatIgnoresLocalQueue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &liveLink{ctrl: &decodeWire{}}
		// The sampler got its clock reading before the control writer
		// was available. Only the actual on-wire interval belongs to RTT.
		at := time.Now()
		time.Sleep(300 * time.Millisecond)
		if _, _, _, err := l.measureRTT(at); err != nil {
			t.Fatal(err)
		}
		if l.pendingPing != time.Now() || l.pingStart != l.pendingPing {
			t.Fatal("ping clocks did not start together at the writer")
		}
		l.pong(time.Now().Add(6 * time.Millisecond))
		if l.rtt != 6*time.Millisecond {
			t.Fatal("local queue included in ping", l.rtt)
		}
	})
}

func TestLiveSignalSameTickRTT(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		for _, tc := range []struct {
			age, rtt time.Duration
			valid    bool
		}{
			{0, 0, true},
			{0, 425 * time.Microsecond, true}, // only the frame clock saw the trip
			{liveRTTFreshness, liveRTTFreshness, true},
			{0, liveRTTFreshness + 1, false},
			{liveRTTFreshness + 1, 0, false},
			{0, -1, false},
			{-1, 0, false},
		} {
			l := liveLink{ctrl: &decodeWire{}, pendingPing: now.Add(-tc.age), pingStart: now.Add(-tc.rtt)}
			l.pong(now)
			if !l.pendingPing.IsZero() || !l.pingStart.IsZero() {
				t.Fatal("pong left a pending clock", tc)
			}
			rtt, valid, fresh, err := l.measureRTT(now)
			if err != nil || valid != tc.valid || fresh != tc.valid || valid && (rtt != tc.rtt || l.lastPong != now) {
				t.Fatalf("%+v: %v valid=%t fresh=%t pong=%v err=%v", tc, rtt, valid, fresh, l.lastPong, err)
			}
		}
	})
}

func TestLiveSignalClockDomains(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := liveLink{ctrl: &decodeWire{}, frameClock: frameclock.New()}
		if l.frameClock.Stamp(time.Time{}).IsZero() {
			t.Skip("QPC unavailable")
		}
		// Advance only virtual Go time. Mixing the two origins would now
		// either disconnect the session or discard an immediate reply.
		time.Sleep(time.Minute)
		now := time.Now()
		if err := l.send(proto.CtrlPing, nil); err != nil {
			t.Fatal(err)
		}
		if l.pendingPing != now || l.pingStart.IsZero() || !l.pingStart.Before(now) {
			t.Fatal("wrong ping clocks", l.pendingPing, l.pingStart)
		}
		if _, _, _, err := l.measureRTT(now.Add(15 * time.Second)); err != nil {
			t.Fatal(err)
		}
		l.pong(now)
		if l.lastPong != now {
			t.Fatal("lost same-tick pong or recorded a frame-clock timestamp")
		}
	})
}

func TestLiveSignalHostTimingsAfterPathChange(t *testing.T) {
	l := &liveLink{}
	old := nat.ProbeResult{Route: "direct", LocalCandidate: "host", RemoteCandidate: "srflx", AddressFamily: "IPv4"}
	m := liveSessionModel{conn: accountDesktopConnection(old)}
	pi := ident.PeerInfo{VideoRatesV1: true, CaptureFPS10: 600, EncodeFPS10: 600, VideoWriteP95US: 900, CaptureWriteP95US: 1250}
	m.updateHostReadings(pi, time.Now())
	old.AddressFamily = "IPv6"
	if !l.refreshDesktopPath(&m, old, false, &qualitySample{}) {
		t.Fatal("path change undetected")
	}
	start := time.Now()
	m.updateHostReadings(pi, start.Add(2500*time.Millisecond))
	if m.stats.CaptureFPS == "" || m.stats.CaptureWriteP95 != "" || m.stats.VideoWriteP95 != "" {
		t.Fatal("mixed-path window", m.stats)
	}
	m.updateHostReadings(pi, start.Add(3100*time.Millisecond))
	if m.stats.VideoWriteP95 == "" || m.stats.CaptureWriteP95 == "" {
		t.Fatal("new samples ignored", m.stats)
	}
}

func (s *liveDecodeStats) add(outputs uint64, feed time.Duration) {
	s.recordFeed(outputs, feed, sessionAccessUnit{}, time.Time{}, noMerge)
}

func TestLiveSignalConcurrentDecoderSnapshot(t *testing.T) {
	var s liveDecodeStats
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 10000; i++ {
			s.add(2, 16*time.Millisecond)
		}
	}()
	var previous uint64
	for previous < 20000 {
		count, elapsed, _ := s.sample()
		if elapsed != time.Duration(count-previous)*8*time.Millisecond {
			t.Fatalf("split sample %d -> %d took %v", previous, count, elapsed)
		}
		previous = count
	}
	<-done
}
