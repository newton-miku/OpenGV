package main

import (
	"context"
	"errors"
	"io"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"opengv/internal/desktopui"
	"opengv/internal/nat"
)

// Run just the sampler against a memory presenter and a synctest clock.
func startLiveTrafficSampler(t *testing.T, l *liveLink) func(time.Duration) desktopui.SessionStats {
	t.Helper()
	l.presenter = &livePresenter{schedule: func(f func()) { f() }, apply: func(liveSessionModel, liveFrame) []byte { return nil }}
	if l.desktop != nil {
		l.presenter.model.conn = accountDesktopConnection(desktopRouteSnapshot(l.desktop))
	} else if l.viewPath != nil {
		l.presenter.model.conn = accountDesktopConnection(desktopRouteSnapshot(l.viewPath))
	}
	if l.started.IsZero() {
		l.started = time.Now()
	}
	l.desktopCtx = t.Context()
	done := make(chan error, 1)
	go func() { done <- l.sample(l.desktopCtx, nil) }()
	t.Cleanup(func() {
		if err := <-done; err != nil {
			t.Errorf("sampler: %v", err)
		}
	})
	synctest.Wait()
	return func(d time.Duration) desktopui.SessionStats {
		time.Sleep(d)
		synctest.Wait()
		return decoderModel(l.presenter).stats
	}
}

func TestLiveTrafficVideoBytesAndRate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &liveLink{videoOnly: true, watchOnly: true}
		advance := startLiveTrafficSampler(t, l)
		if s := advance(time.Second); s.Duration != "00:00:01" || s.VideoBytes != 0 || s.VideoKbps != 0 || s.Bitrate != "" || s.RTTTrend != (desktopui.RTTTrend{}) {
			t.Fatalf("no packets yet: %+v", s)
		}

		// Both copies include the fragment header, even before the first
		// complete frame. A malformed datagram contributes nothing.
		frag := liveTestFragment(1, 0, 2, []byte{1, 2, 3})
		packets := [][]byte{{0xff}, frag, frag}
		err := l.readVideo(t.Context(), func(context.Context) ([]byte, error) {
			if len(packets) == 0 {
				return nil, io.EOF
			}
			p := packets[0]
			packets = packets[1:]
			return p, nil
		}, make(chan sessionAccessUnit, 1))
		if !errors.Is(err, io.EOF) {
			t.Fatal(err)
		}
		total := uint64(2 * len(frag))
		if s := advance(time.Second); s.VideoBytes != total || s.VideoKbps != float64(total)*8/1000 || s.Bitrate != "0.2 Kbps" || s.FPS != "" {
			t.Fatalf("partial frame or unrounded rate lost: %+v", s)
		}
		l.bytes.Add(1 << 32)
		advance(time.Second)
		l.bytes.Add(125000)
		total += 1<<32 + 125000
		if s := advance(time.Second); s.VideoBytes != total || s.VideoKbps != 1000 || s.Bitrate != "1.0 Mbps" {
			t.Fatalf("cumulative bytes vs interval rate: %+v", s)
		}
		if s := advance(time.Second); s.VideoBytes != total || s.VideoKbps != 0 || s.Bitrate != "0.0 Kbps" {
			t.Fatalf("idle after receiving video: %+v", s)
		}
	})
}

func TestLiveTrafficRTTFreshOnly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &liveLink{ctrl: &decodeWire{}, watchOnly: true}
		advance := startLiveTrafficSampler(t, l)
		if s := advance(time.Second); s.RTT != "" || s.RTTTrend != (desktopui.RTTTrend{}) {
			t.Fatalf("no pong yet: %+v", s)
		}
		l.pong(time.Now())
		if s := advance(time.Second); s.RTT != "0 ms" || s.RTTTrend != (desktopui.RTTTrend{Valid: 1 << 29}) {
			t.Fatalf("measured zero lost: %+v", s)
		}
		if s := advance(time.Second); s.RTT != "0 ms" || s.RTTTrend != (desktopui.RTTTrend{Valid: 1 << 28}) {
			t.Fatalf("cached RTT counted again: %+v", s)
		}
		l.pong(time.Now()) // reply to the ping from one second ago
		want := desktopui.RTTTrend{Valid: 1<<27 | 1<<29, Samples: [30]uint16{29: 1000}}
		if s := advance(time.Second); s.RTTTrend != want || s.VideoBytes != 0 || s.Bitrate != "" {
			t.Fatalf("gap or control-only traffic: %+v", s)
		}
		want = desktopui.RTTTrend{Valid: 1<<24 | 1<<26, Samples: [30]uint16{26: 1000}}
		if s := advance(3 * time.Second); s.RTT != "" || s.RTTTrend != want {
			t.Fatalf("history after text expires: %+v", s)
		}
	})
}

func TestLiveTrafficRTTDelayedTicks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := &liveSignalDelayedWire{delays: []time.Duration{0, 7 * time.Millisecond, 0, 1800 * time.Millisecond}}
		// The heartbeat ticker can start later than the session clock.
		// A 7ms delay must not turn two pongs into one at a rounding edge.
		l := &liveLink{ctrl: w, watchOnly: true, started: time.Now().Add(-496 * time.Millisecond)}
		advance := startLiveTrafficSampler(t, l)
		advance(time.Second)
		l.pong(time.Now())
		advance(1007 * time.Millisecond)
		l.pong(time.Now())
		want := desktopui.RTTTrend{Valid: 1<<28 | 1<<29, Samples: [30]uint16{29: 7}}
		if s := advance(993 * time.Millisecond); s.RTTTrend != want {
			t.Fatalf("small jitter broke adjacent samples: %+v", s.RTTTrend)
		}

		// The t=4s write finishes at 5.8s. Slots 4 and 5 stay blank;
		// the next tick at 6s is still in the same rounded second.
		l.pong(time.Now())
		l.bytes.Add(350000)
		want = desktopui.RTTTrend{Valid: 1<<25 | 1<<26 | 1<<29, Samples: [30]uint16{26: 7}}
		if s := advance(2800 * time.Millisecond); s.RTTTrend != want || s.VideoKbps != 1000 {
			t.Fatalf("blocked heartbeat: %+v", s)
		}
		if s := advance(200 * time.Millisecond); s.RTTTrend != want {
			t.Fatalf("catch-up tick aged history twice: %+v", s.RTTTrend)
		}
	})
}

func TestLiveTrafficRTTWindow(t *testing.T) {
	var trend desktopui.RTTTrend
	for ms := 1; ms <= 31; ms++ {
		trend = nextLiveRTTTrend(trend, 1, time.Duration(ms)*time.Millisecond, true)
	}
	if trend.Valid != 1<<30-1 || trend.Samples[0] != 2 || trend.Samples[29] != 31 {
		t.Fatalf("rolling window: %+v", trend)
	}
	if got := nextLiveRTTTrend(trend, 30, 0, false); got != (desktopui.RTTTrend{}) {
		t.Fatalf("stale window: %+v", got)
	}
	if got := nextLiveRTTTrend(trend, 3600, 0, true); got != (desktopui.RTTTrend{Valid: 1 << 29}) {
		t.Fatalf("first sample after long pause: %+v", got)
	}
}

type liveTrafficLink struct {
	qualitySampleLink
	current atomic.Pointer[nat.ProbeResult]
}

func (w *liveTrafficLink) Route() (nat.ProbeResult, error) { return *w.current.Load(), nil }

type liveSwappingLink struct {
	liveTrafficLink
	generation atomic.Uint64
	inRoute    atomic.Bool
}

func (w *liveSwappingLink) Swaps() uint64 { return w.generation.Load() }
func (w *liveSwappingLink) Route() (nat.ProbeResult, error) {
	if w.inRoute.Swap(false) {
		w.generation.Add(1)
	}
	return w.liveTrafficLink.Route()
}

func TestLiveTrafficIdenticallyLabelledPaths(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := &liveSwappingLink{}
		w.current.Store(&nat.ProbeResult{Route: "direct", LocalCandidate: "srflx", RemoteCandidate: "prflx", AddressFamily: "IPv4"})
		l := &liveLink{desktop: w}
		advance := startLiveTrafficSampler(t, l)
		advance(time.Second)
		tick := func() desktopui.SessionStats {
			l.pong(time.Now().Add(10 * time.Millisecond))
			l.bytes.Add(125000)
			return advance(time.Second)
		}
		if s := tick(); s.VideoKbps != 1000 || s.RTTTrend.Valid == 0 {
			t.Fatalf("no initial path: %+v", s)
		}
		w.generation.Add(1)
		if s := tick(); s.VideoBytes != 250000 || s.Bitrate != "" || s.RTTTrend.Valid != 0 {
			t.Fatalf("replacement kept measurements: %+v", s)
		}
		if s := tick(); s.VideoKbps != 1000 || s.RTTTrend.Valid != 0 {
			t.Fatalf("first late pong: %+v", s)
		}
		w.inRoute.Store(true)
		if s := tick(); s.VideoBytes != 500000 || s.Bitrate != "" || s.RTTTrend.Valid != 0 {
			t.Fatalf("raced route retained: %+v", s)
		}
		if s := tick(); s.Bitrate != "" {
			t.Fatalf("mixed sample after swap: %+v", s)
		}
		if s := tick(); s.VideoBytes != 750000 || s.VideoKbps != 1000 {
			t.Fatalf("inactive after swap: %+v", s)
		}
	})
}

// No application control interface, only local route snapshots.
type trafficViewPath struct {
	current atomic.Pointer[nat.ProbeResult]
}

func (v *trafficViewPath) Route() (nat.ProbeResult, error) {
	if route := v.current.Load(); route != nil {
		return *route, nil
	}
	return nat.ProbeResult{}, io.EOF
}

func TestLiveTrafficViewOnlyPath(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		v := &trafficViewPath{}
		v.current.Store(&nat.ProbeResult{Route: "direct", LocalCandidate: "host", RemoteCandidate: "host"})
		l := &liveLink{videoOnly: true, watchOnly: true, viewPath: v}
		advance := startLiveTrafficSampler(t, l)
		tick := func(wantTransport string, total uint64, wantRate float64) {
			t.Helper()
			l.bytes.Add(125000)
			s := advance(time.Second)
			m := decoderModel(l.presenter)
			if m.conn.Transport != wantTransport || s.VideoBytes != total || s.VideoKbps != wantRate || s.RTT != "" || s.RTTTrend.Valid != 0 || !l.pendingPing.IsZero() {
				t.Fatalf("view-only route %q: %+v", m.conn.Transport, s)
			}
		}
		tick("ICE 直连", 125000, 1000)
		v.current.Store(nil)
		tick(desktopui.SessionTransportUnavailable, 250000, 0)
		v.current.Store(&nat.ProbeResult{Route: "relay", LocalCandidate: "host", RemoteCandidate: "relay"})
		tick("UDP relay", 375000, 0)
		tick("UDP relay", 500000, 1000)
	})
}

func TestLiveTrafficRouteChange(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := &liveTrafficLink{}
		first := nat.ProbeResult{Route: "direct", LocalCandidate: "host", RemoteCandidate: "srflx", AddressFamily: "IPv4"}
		w.current.Store(&first)
		l := &liveLink{desktop: w}
		advance := startLiveTrafficSampler(t, l)
		advance(time.Second)
		l.pong(time.Now().Add(9 * time.Millisecond))
		l.bytes.Add(125000)
		if s := advance(time.Second); s.RTTTrend.Valid != 1<<29 || s.RTTTrend.Samples[29] != 9 || s.VideoBytes != 125000 {
			t.Fatalf("first path: %+v", s)
		}
		l.pong(time.Now().Add(11 * time.Millisecond))
		second := first
		second.AddressFamily = "IPv6"
		w.current.Store(&second)
		l.bytes.Add(125000)
		if s := advance(time.Second); s.RTTTrend != (desktopui.RTTTrend{}) || s.RTT != "" || s.VideoBytes != 250000 || s.Bitrate != "" || s.VideoKbps != 0 {
			t.Fatalf("mixed-path sample: %+v", s)
		}
		l.pong(time.Now().Add(12 * time.Millisecond)) // ping straddled the switch
		if s := advance(time.Second); s.RTTTrend != (desktopui.RTTTrend{}) || s.VideoBytes != 250000 {
			t.Fatalf("late pong restored old history: %+v", s)
		}
		l.pong(time.Now().Add(21 * time.Millisecond))
		l.bytes.Add(250000)
		want := desktopui.RTTTrend{Valid: 1 << 29, Samples: [30]uint16{29: 21}}
		if s := advance(time.Second); s.RTTTrend != want || s.VideoBytes != 500000 || s.VideoKbps != 2000 {
			t.Fatalf("new path: %+v", s)
		}
		w.current.Store(&nat.ProbeResult{})
		if s := advance(2 * time.Second); s.RTTTrend != (desktopui.RTTTrend{}) || s.VideoBytes != 500000 || s.Bitrate != "" || s.VideoKbps != 0 {
			t.Fatalf("unavailable path: %+v", s)
		}
	})
}
