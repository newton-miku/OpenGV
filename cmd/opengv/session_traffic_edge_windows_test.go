package main

import (
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/egoist/mygo/ui"

	"opengv/internal/desktopui"
	"opengv/internal/nat"
)

func TestLiveTrafficPanelAfterRouteRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		wire := &liveTrafficLink{}
		wire.current.Store(&nat.ProbeResult{Route: "direct", LocalCandidate: "host", RemoteCandidate: "host"})
		l := &liveLink{desktop: wire}
		rx := decodeRig{link: l, units: make(chan sessionAccessUnit, 1)}
		advance := startLiveTrafficSampler(t, l)

		// The tester owns the UI. Apply snapshots on this goroutine, not
		// from the sampler's synchronous, in-memory scheduling callback.
		s := &desktopui.Session{Conn: decoderModel(l.presenter).conn}
		panel := ui.NewTester(s.View, 640, 360)
		if err := panel.Click("连接信息"); err != nil {
			t.Fatal(err)
		}
		check := func(total uint64, kbps float64, bitrate, traffic string) {
			t.Helper()
			advance(time.Second)
			m := decoderModel(l.presenter)
			s.Conn, s.Stats = m.conn, m.stats
			panel.Frame()
			if s.Stats.VideoBytes != total || s.Stats.VideoKbps != kbps || s.Stats.Bitrate != bitrate {
				t.Fatalf("got %d bytes, %g Kbps, %q; want %d, %g, %q", s.Stats.VideoBytes, s.Stats.VideoKbps, s.Stats.Bitrate, total, kbps, bitrate)
			}
			texts := panel.Texts()
			if !slices.Contains(texts, traffic) || (bitrate != "" && !slices.Contains(texts, bitrate)) {
				t.Fatalf("want %q and %q in connection panel: %v", bitrate, traffic, texts)
			}
		}

		head := liveTestFragment(1, 0, 2, []byte{1, 2, 3})
		rx.receive(t, head, liveTestFragment(1, 1, 3, []byte{4})) // conflicting fragment count
		check(13, 0.104, "0.1 Kbps", "13 B/s · 共 13 B")

		wire.current.Store(&nat.ProbeResult{})
		rx.receive(t, head) // duplicate during route outage
		check(26, 0, "", "共 26 B")

		// Seed a huge byte history in the suppressed interval. Tiny deltas on
		// the new route disappear if totals are converted to float64 too early.
		const base = uint64(1) << 63
		l.bytes.Add(base)
		wire.current.Store(&nat.ProbeResult{Route: "relay", LocalCandidate: "host", RemoteCandidate: "relay"})
		rx.receive(t, liveTestFragment(10, 0, 1, []byte{0, 0, 1, 0x65})) // evicts frame 1
		check(base+40, 0, "", "共 9.22 EB")

		// Both late copies cost bandwidth without reviving the frame. Reusing
		// the rounded 0.2 Kbps readout would show 25 B/s instead of 26.
		tail := liveTestFragment(1, 1, 2, []byte{4, 5, 6})
		rx.receive(t, tail, tail)
		check(base+66, 0.208, "0.2 Kbps", "26 B/s · 共 9.22 EB")
		rx.receive(t, tail[:len(tail)-1]) // truncated even though the header parses
		check(base+66, 0, "0.0 Kbps", "0 B/s · 共 9.22 EB")
		if l.lost.Load() != 1 || l.completed.Load() != 1 {
			t.Fatalf("lost=%d completed=%d", l.lost.Load(), l.completed.Load())
		}
	})
}
