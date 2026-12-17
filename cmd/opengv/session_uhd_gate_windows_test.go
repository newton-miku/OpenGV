package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// The shared log is emitted on the first successful shared Present, not
// the first texture delivery. A stalled renderer can switch before that
// happens. Require the explicit switch log AND checkUHDPressureTrace.
func checkUHDPathLog(log string, pressure, forced bool) error {
	shared := strings.Contains(log, "OpenGV shared D3D11 video")
	switched := strings.Contains(log, "OpenGV shared video stalled, switching to D3D11 NV12 readback")
	if switched != pressure || pressure && forced || !pressure && shared == forced {
		return fmt.Errorf("unexpected GPU path: pressure=%t forced=%t shared_present=%t switched=%t", pressure, forced, shared, switched)
	}
	return nil
}

func TestUHDPlaybackPathLog(t *testing.T) {
	const shared = "OpenGV shared D3D11 video\n"
	const switched = "OpenGV shared video stalled, switching to D3D11 NV12 readback\n"
	for _, tc := range []struct {
		log                     string
		pressure, forced, valid bool
	}{
		{shared, false, false, true},
		{"", false, true, true},
		{shared, false, true, false},
		{"", false, false, false},
		{shared + switched, true, false, true},
		{switched, true, false, true},
		{switched, true, true, false},
		{switched, false, true, false},
		{shared + switched, false, false, false},
		{shared, true, false, false},
		{"", true, false, false},
	} {
		if err := checkUHDPathLog(tc.log, tc.pressure, tc.forced); (err == nil) != tc.valid {
			t.Fatalf("log decision for %+v: %v", tc, err)
		}
	}
}

// A readback frame alone could be a boot image or an import failure.
// Require the worker's explicit signal and continuing non-boot NV12
// presents after the switch. Counts are sampled on different threads.
func checkUHDPressureTrace(data []loopbackReading) error {
	var switched bool
	var first, latest uint64
	for i, r := range data {
		p := r.Pipeline
		if p == nil || p.BootNV12Presents > 1 || p.BootNV12Presents > p.NV12Presents {
			return fmt.Errorf("invalid DXGI counters at sample %d", i)
		}
		if !p.PressureReadback {
			if switched || r.ReadbackMerged != 0 || p.SpikeDepth != 0 || p.NV12Presents != p.BootNV12Presents {
				return fmt.Errorf("unverified readback at sample %d", i)
			}
			continue
		}
		if !switched {
			switched = true
			first = p.NV12Presents
		}
		if p.NV12Presents < latest {
			return fmt.Errorf("readback count regressed at sample %d", i)
		}
		latest = p.NV12Presents
	}
	if !switched || latest <= first || latest <= 1 {
		return fmt.Errorf("no sustained automatic NV12 presentation (switched=%t, first=%d, last=%d)", switched, first, latest)
	}
	return nil
}

func TestUHDPlaybackPressureEvidence(t *testing.T) {
	for _, issue := range []string{"", "missing", "boot only", "forced", "late", "reverted", "regressed", "no progress", "early merge", "unexpected spike"} {
		t.Run(issue, func(t *testing.T) {
			start := pipelineReading{BootNV12Presents: 1, NV12Presents: 1}
			change := pipelineReading{PressureReadback: true, BootNV12Presents: 1, NV12Presents: 3}
			end := change
			end.NV12Presents = 8
			data := []loopbackReading{{Pipeline: &start}, {Pipeline: &change}, {Pipeline: &end}}
			switch issue {
			case "missing":
				data[0].Pipeline = nil
			case "boot only":
				change.NV12Presents, end.NV12Presents = 1, 1
			case "forced":
				start.NV12Presents = 2
			case "late":
				change = start
			case "reverted":
				end = start
			case "regressed":
				end.NV12Presents = 2
			case "no progress":
				end = change
			case "early merge":
				data[0].ReadbackMerged = 1
			case "unexpected spike":
				start.SpikeDepth = 6
			}
			if err := checkUHDPressureTrace(data); (err != nil) != (issue != "") {
				t.Fatalf("unexpected evidence decision: %v", err)
			}
		})
	}
}

// checkUHDPresentation has already validated the cumulative counters and
// readback budget. The first report includes decoder startup; use it only
// as a baseline. IDR requests, gaps and merges belong to individual windows.
func uhdPlaybackIssues(data []loopbackReading, fps int) []string {
	const (
		stall       = 100 * time.Millisecond
		minWindow   = 750 * time.Millisecond
		goodReceive = 0.90 // fraction of source fps
		minDecode   = 0.95 // fraction of received AUs
		minPresent  = 0.80 // fraction of the lower of source and actual viewer Hz
	)
	var issues []string
	qualified, slow, lowPresent := 0, 0, 0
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
		} else if p := cur.Pipeline; p != nil && p.PresentAgeUS >= stall.Microseconds() {
			report("DXGI gap still open: %.2f ms since last picture (limit %v)", float64(p.PresentAgeUS)/1000, stall)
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
		eligible := elapsed >= minWindow && receiveFPS >= goodReceive*float64(fps)
		if eligible {
			qualified++
		}
		// A steady 24 fps stream on a 60 Hz monitor never trips a
		// 100 ms gap. Measure actual new DXGI pictures independently of
		// decode, draw counters and merged readbacks. An unmeasured
		// monitor cannot turn the strict test into a lower-rate pass.
		if p := cur.Pipeline; !eligible || p == nil {
			lowPresent = 0
		} else if p.WindowHz < 24 || p.WindowHz > 1000 {
			lowPresent = 0
			report("missing viewer refresh rate for DXGI presentation gate")
		} else if target := min(fps, int(p.WindowHz)); float64(presented) < minPresent*float64(target)*elapsed.Seconds() {
			lowPresent++
			if lowPresent == 2 {
				report("DXGI presentation below %.0f%% for two consecutive windows; last %.1f/%d fps (source %d fps, viewer %d Hz)",
					100*minPresent, float64(presented)/elapsed.Seconds(), target, fps, p.WindowHz)
			}
		} else {
			lowPresent = 0
		}
		// A catch-up tick, weak input or a recovered decoder breaks the streak.
		if !eligible || float64(work) >= minDecode*float64(received) {
			slow = 0
			continue
		}
		slow++
		if slow == 2 {
			report("decode below %.0f%% of received AUs for two consecutive windows; last: %.1f/%d fps received, %d outputs + %d merged for %d AUs",
				100.0*minDecode, receiveFPS, fps, outputs, cur.ReadbackMerged, received)
		}
	}
	// Require two thirds of post-startup windows to exercise the decoder
	// at the intended input rate. Allow one outlier even on short traces,
	// but never let weak input exempt the entire run from the decode gate.
	windows := len(data) - 1
	if windows > 0 && (qualified == 0 || windows-qualified > max(1, windows/3)) {
		issues = append(issues, fmt.Sprintf("%d-%d ms: insufficient receive coverage: %d/%d windows at >= %.0f%% of %d fps for >= %v",
			data[0].ElapsedMS, data[windows].ElapsedMS, qualified, windows, 100.0*goodReceive, fps, minWindow))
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
			P95US: 17_000, MaxUS: 24_000, Pipeline: &pipelineReading{WindowHz: 60},
		}
	}
	ok := window(240, 240)
	ok.QueueMaxUS = 150_000
	idr, pressure, missing, gap, sparse := ok, ok, ok, ok, ok
	idr.Pipeline = &pipelineReading{IDRRequests: 1, WindowHz: 60}
	pressure.Pipeline = &pipelineReading{PressureDrops: 1, WindowHz: 60}
	missing.Pipeline = nil
	gap.MaxUS = 100_000
	trailing := ok
	trailing.Presented = 30
	trailing.Pipeline = &pipelineReading{PresentAgeUS: 500000, WindowHz: 60}
	slowUI := window(144, 144)
	slowUI.Presented, slowUI.P95US, slowUI.MaxUS = 24, 42000, 43000
	justEnough, cinema, unknown, faster := slowUI, slowUI, slowUI, slowUI
	justEnough.Presented = 48
	cinema.Pipeline = &pipelineReading{WindowHz: 24}
	unknown.Pipeline = &pipelineReading{}
	faster.Pipeline = &pipelineReading{WindowHz: 240}
	faster.Presented = 116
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
	weak := window(60, 30)
	weak.Presented, weak.P95US, weak.MaxUS = 30, 34_000, 40_000
	boundary := window(162, 162)
	boundary.ElapsedMS = 750 // exactly 90% of 240 fps over the shortest eligible window

	for _, tc := range []struct {
		name    string
		fps     int
		windows []loopbackReading
		want    string
	}{
		{"startup ignored and 60 Hz display", 240, []loopbackReading{ok, ok}, ""},
		{"stable low DXGI rate", 144, []loopbackReading{slowUI, slowUI}, "DXGI presentation below"},
		{"isolated low DXGI rate", 144, []loopbackReading{slowUI, justEnough, slowUI}, ""},
		{"weak receive breaks DXGI streak", 144, []loopbackReading{slowUI, weak, slowUI}, ""},
		{"display mode caps target", 144, []loopbackReading{cinema, cinema}, ""},
		{"source caps target", 144, []loopbackReading{faster, faster}, ""},
		{"missing refresh evidence", 144, []loopbackReading{unknown, ok}, "missing viewer refresh"},
		{"post-startup request", 240, []loopbackReading{idr, ok}, "unexpected IDR"},
		{"pressure even without IDR", 144, []loopbackReading{pressure, ok}, "queue pressure"},
		{"missing request evidence", 240, []loopbackReading{ok, missing}, "missing pipeline"},
		{"one measured pause", 240, []loopbackReading{ok, gap}, "DXGI gap"},
		{"stall before last sample", 240, []loopbackReading{ok, trailing}, "DXGI gap still open"},
		{"too few pictures to publish a maximum", 240, []loopbackReading{ok, sparse}, "DXGI gap"},
		{"isolated shortfalls", 240, []loopbackReading{slow, ok, slow}, ""},
		{"weak input breaks streak", 240, []loopbackReading{slow, limited, slow}, ""},
		{"receive rate uses elapsed time", 240, []loopbackReading{slow, long}, ""},
		{"catch-up tick", 240, []loopbackReading{slow, short}, ""},
		{"persistently weak input", 144, []loopbackReading{weak, weak, weak, weak, weak, weak}, "insufficient receive coverage: 0/6"},
		{"short and weak windows dilute coverage", 240, []loopbackReading{ok, short, ok, limited, ok, long}, "insufficient receive coverage: 3/6"},
		{"two thirds at target suffice", 240, []loopbackReading{ok, short, ok, limited, ok, boundary}, ""},
		{"coverage rounds up", 240, []loopbackReading{ok, limited, ok, limited, ok}, "insufficient receive coverage: 3/5"},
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
