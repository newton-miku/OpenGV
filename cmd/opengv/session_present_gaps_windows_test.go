package main

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"opengv/internal/desktopcore"
)

func TestSessionDecoderSeparatesReorderAndQueue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var l liveLink
		var r desktopcore.Receiver
		q := make(chan sessionAccessUnit, 3)
		push := func(id, i, n uint16, data ...byte) {
			valid, _, lost, dropped := desktopcore.PushAs(&r, liveTestFragment(id, i, n, data), q, l.asSessionUnit)
			if !valid || lost+dropped != 0 {
				t.Fatal("unexpected video loss")
			}
		}
		var stats liveDecodeStats
		for i := uint16(0); i < 20; i += 2 {
			push(i, 0, 2, 0, 0, 1)
			push(i+1, 0, 1, 0, 0, 1, 0x41)
			time.Sleep(2 * time.Millisecond)
			push(i, 1, 2, 0x65)
			time.Sleep(10 * time.Millisecond)
			for j := range 2 {
				u := <-q
				if u.id != i+uint16(j) || u.held != time.Duration(j)*2*time.Millisecond {
					t.Fatalf("unit %d hold=%v", u.id, u.held)
				}
				stats.recordFeed(1, time.Millisecond, u, time.Now(), noMerge)
			}
		}
		out, feed, delays := stats.sample()
		if out != 20 || feed != 20*time.Millisecond || delays.count != 20 || delays.queueP95 != 10*time.Millisecond || delays.queueMax != 10*time.Millisecond || delays.holdMax != 2*time.Millisecond {
			t.Fatalf("mixed stages: output=%d feed=%v %+v", out, feed, delays)
		}
		if _, _, idle := stats.sample(); idle != (liveDecoderDelays{}) {
			t.Fatal("stale queue measurements")
		}
	})
}

func TestSessionDecoderSameTickReorder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		l := liveLink{holdStart: start}
		u := desktopcore.AccessUnit{ID: 3, HeldAt: start}
		if a := l.asSessionUnit(u); !a.reordered || a.held != 0 || !a.queuedAt.Equal(start) {
			t.Fatalf("same-tick hold must remain distinct from ordinary queueing: %+v", a)
		}
		l.holdStart = time.Time{}
		time.Sleep(200 * time.Microsecond)
		if a := l.asSessionUnit(u); !a.reordered || a.held != 200*time.Microsecond || !a.queuedAt.Equal(time.Now()) {
			t.Fatalf("failed to fall back to Go interval: %+v", a)
		}
	})
}

func TestPresentIntervals(t *testing.T) {
	var g livePresentGaps
	at := time.Now()
	const ms = time.Millisecond
	add := func(n int, dt time.Duration) {
		for range n {
			at = at.Add(dt)
			g.record(at)
		}
	}
	check := func(a, b time.Duration) {
		t.Helper()
		if p, m := g.sample(); p != a || m != b {
			t.Fatalf("P95=%v max=%v; want %v, %v", p, m, a, b)
		}
	}
	check(0, 0)
	add(20, 7*ms) // nineteen gaps, not a distribution yet
	check(0, 0)
	add(1, 350*ms) // across a sample edge
	add(19, 7*ms)
	check(7*ms, 350*ms)
	add(2, 18*ms)
	add(18, 8*ms)
	check(18*ms, 18*ms)
	check(0, 0) // no new output; clear the prior origin
	at = at.Add(time.Minute)
	add(23, 4*ms)
	check(4*ms, 4*ms)
	add(19, 200*ms)
	g.reset()
	add(20, 2*ms)
	check(0, 0)
	add(1, 500*ms)
	add(512, 6*ms)
	check(6*ms, 6*ms) // bounded newest intervals, even across wrap
	if n := testing.AllocsPerRun(500, func() { add(1, ms) }); n != 0 {
		t.Fatalf("allocated on a presentation: %g", n)
	}
}

func TestPresentIntervalsParallel(t *testing.T) {
	var g livePresentGaps
	var workers sync.WaitGroup
	workers.Go(func() {
		for range 8192 {
			g.record(time.Now())
		}
	})
	workers.Go(func() {
		for range 256 {
			if p, m := g.sample(); p < 0 || m < p {
				t.Errorf("unordered intervals %v/%v", p, m)
			}
		}
	})
	workers.Go(func() {
		for range 50 {
			g.reset()
		}
	})
	workers.Wait()
}

func TestPresentIntervalsLiveStats(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		p := &livePresenter{schedule: func(f func()) { f() }, apply: func(liveSessionModel, liveFrame) []byte { return nil }}
		l := &liveLink{presenter: p, videoOnly: true, watchOnly: true, started: time.Now()}
		go func() { _ = l.sample(ctx, nil) }()
		synctest.Wait()
		l.decodeStats.add(60, 12*time.Millisecond)
		p.presentGaps.record(time.Now())
		for i := range 30 {
			delay := 15 * time.Millisecond
			if i == 10 {
				delay = 35 * time.Millisecond
			}
			time.Sleep(delay)
			p.presentGaps.record(time.Now())
			p.presented.Add(1)
		}
		time.Sleep(time.Second - time.Since(l.started))
		synctest.Wait()
		s := decoderModel(p).stats
		if s.FPS != "60.0 fps" || s.PresentFPS != "30.0 fps" || s.PresentGapP95 != "15.00 ms" || s.PresentGapMax != "35.00 ms" {
			t.Fatalf("unrelated counters conflated: %+v", s)
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if s := decoderModel(p).stats; s.PresentGapP95 != "" || s.PresentGapMax != "" || s.PresentFPS != "0.0 fps" {
			t.Fatalf("idle stats: %+v", s)
		}
	})
}
