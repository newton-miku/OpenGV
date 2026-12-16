package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// checkUHDPresentation has already validated the cumulative counters and
// readback budget. The first report includes decoder startup; use it only
// as a baseline. IDR requests, gaps and merges belong to individual windows.
func uhdPlaybackIssues(data []loopbackReading, fps int) []string {
	const (
		stall       = 100 * time.Millisecond
		minWindow   = 750 * time.Millisecond
		goodReceive = 0.90 // fraction of source fps
		minDecode   = 0.95 // fraction of received AUs
	)
	var issues []string
	slow := 0
	for i := 1; i < len(data); i++ {
		prev, cur := data[i-1], data[i]
		elapsed := time.Duration(cur.ElapsedMS-prev.ElapsedMS) * time.Millisecond
		report := func(format string, args ...any) {
			message := fmt.Sprintf(format, args...)
			issues = append(issues, fmt.Sprintf("%d-%d ms: %s", prev.ElapsedMS, cur.ElapsedMS, message))
		}
		if cur.Pipeline == nil {
			report("missing pipeline evidence for IDR requests; check the client build")
		} else {
			if cur.Pipeline.IDRRequests != 0 {
				report("unexpected IDR requests: %d", cur.Pipeline.IDRRequests)
			}
			if cur.Pipeline.PressureDrops != 0 {
				report("queue pressure lost %d complete AUs", cur.Pipeline.PressureDrops)
			}
		}

		// Measure gaps between new DXGI pictures, not queue time, work per
		// frame or a shortfall relative to the source's frame rate.
		presented := cur.Presented - prev.Presented
		if cur.MaxUS >= stall.Microseconds() {
			report("DXGI gap %.2f ms (limit %v)", float64(cur.MaxUS)/1000, stall)
		} else if uint64(elapsed/stall) > presented {
			// Even if the last gap hasn't ended yet, including both edges
			// n presents divide the window into only n+1 intervals.
			report("DXGI gap at least %v: only %d new pictures in %v", stall, presented, elapsed)
		}

		// As in liveLink.sample, a confirmed merge saved a CPU readback,
		// not a compressed AU decode. Never credit it as a presentation.
		received := cur.Received - prev.Received
		outputs := cur.Decoded - prev.Decoded
		work := outputs + cur.ReadbackMerged
		receiveFPS := float64(received) / elapsed.Seconds()
		// A catch-up tick, weak input or a recovered decoder breaks the streak.
		if elapsed < minWindow || receiveFPS < goodReceive*float64(fps) || float64(work) >= minDecode*float64(received) {
			slow = 0
			continue
		}
		slow++
		if slow == 2 {
			report("decode below %.0f%% of received AUs for two consecutive windows; last: %.1f/%d fps received, %d outputs + %d merged for %d AUs",
				100.0*minDecode, receiveFPS, fps, outputs, cur.ReadbackMerged, received)
		}
	}
	return issues
}

func TestLoopbackPipelineSplitLines(t *testing.T) {
	var l mygoFixtureLog
	const line = loopbackPrefix + `{"Received":123}` + "\r\n"
	for i := 0; i <= len(line); i++ {
		l.buf.Reset()
		_, _ = l.Write([]byte("other log\n" + line + line[:i]))
		rows, pos := l.appendReadings(nil, 0)
		_, _ = l.Write([]byte(line[i:] + loopbackPrefix + "malformed\n"))
		rows, pos = l.appendReadings(rows, pos)
		rows, pos = l.appendReadings(rows, pos)
		if len(rows) != 2 || rows[0].Received != 123 || rows[1].Received != 123 || pos != l.buf.Len() {
			t.Fatalf("split at %d yielded %d samples and offset %d", i, len(rows), pos)
		}
	}
}

func TestUHDPlaybackGate(t *testing.T) {
	// Rows below describe interval deltas. Accumulate only the totals
	// used by the gate, just as the loopback sampler does.
	window := func(received, decoded uint64) loopbackReading {
		return loopbackReading{
			ElapsedMS: 1000, Received: received, Decoded: decoded, Presented: 60,
			P95US: 17_000, MaxUS: 24_000, Pipeline: &pipelineReading{},
		}
	}
	ok := window(240, 240)
	ok.QueueMaxUS = 150_000
	idr, pressure, missing, gap, sparse := ok, ok, ok, ok, ok
	idr.Pipeline = &pipelineReading{IDRRequests: 1}
	pressure.Pipeline = &pipelineReading{PressureDrops: 1}
	missing.Pipeline = nil
	gap.MaxUS = 100_000
	sparse.Presented, sparse.P95US, sparse.MaxUS = 3, 0, 0
	slow := window(240, 227)
	slow.Coalesced = 100 // UI replacement cannot make up for missing decodes
	merged := slow
	merged.ReadbackMerged = 1 // 228/240 is exactly 95%
	limited := window(165, 130)
	nearTarget := window(130, 120)
	long := slow
	long.ElapsedMS = 1250
	short := window(24, 20)
	short.ElapsedMS, short.Presented, short.P95US, short.MaxUS = 100, 6, 0, 0

	for _, tc := range []struct {
		name    string
		fps     int
		windows []loopbackReading
		want    string
	}{
		{"startup ignored and 60 Hz display", 240, []loopbackReading{ok, ok}, ""},
		{"post-startup request", 240, []loopbackReading{idr, ok}, "unexpected IDR"},
		{"pressure even without IDR", 144, []loopbackReading{pressure, ok}, "queue pressure"},
		{"missing request evidence", 240, []loopbackReading{ok, missing}, "missing pipeline"},
		{"one measured pause", 240, []loopbackReading{ok, gap}, "DXGI gap"},
		{"too few pictures to publish a maximum", 240, []loopbackReading{ok, sparse}, "DXGI gap"},
		{"isolated shortfalls", 240, []loopbackReading{slow, ok, slow}, ""},
		{"weak input breaks streak", 240, []loopbackReading{slow, limited, slow}, ""},
		{"receive rate uses elapsed time", 240, []loopbackReading{slow, long}, ""},
		{"catch-up tick", 240, []loopbackReading{slow, short}, ""},
		{"good input at 144 fps", 144, []loopbackReading{nearTarget, nearTarget}, "decode below"},
		{"sustained shortfall", 165, []loopbackReading{limited, limited}, "decode below"},
		{"merged readback counts as work", 240, []loopbackReading{merged, slow}, ""},
		{"merge credit expires", 240, []loopbackReading{merged, slow, slow}, "decode below"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := []loopbackReading{{
				ElapsedMS: 1000, Received: 200, Decoded: 90, Presented: 40,
				MaxUS: 350_000, Pipeline: &pipelineReading{IDRRequests: 2},
			}}
			for _, cur := range tc.windows {
				prev := data[len(data)-1]
				cur.ElapsedMS += prev.ElapsedMS
				cur.Received += prev.Received
				cur.Decoded += prev.Decoded
				cur.Coalesced += prev.Coalesced
				cur.Presented += prev.Presented
				data = append(data, cur)
			}
			got := uhdPlaybackIssues(data, tc.fps)
			if tc.want == "" {
				if len(got) != 0 {
					t.Fatalf("unexpected issues: %v", got)
				}
			} else if len(got) != 1 || !strings.Contains(got[0], tc.want) {
				t.Fatalf("issues = %v; want one containing %q", got, tc.want)
			}
		})
	}
}
