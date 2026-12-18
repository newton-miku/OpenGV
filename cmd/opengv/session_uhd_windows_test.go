package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"opengv/internal/media"
	"opengv/internal/proto"
)

const (
	uhdWidth        = 3840
	uhdHeight       = 2160
	uhdBitsPerFrame = 420 // kilobits, as in the direct LAN UHD recommendation
	uhdMinSamples   = 7
)

// This measures the viewer, not the encoder or the monitor. Only generated
// pixels are sent; the process and the local loopback sockets are test-owned.
// Set OGV_TEST_UHD_STRICT=1 to gate the post-startup playback intervals.
func TestMyGoUHDPlayback(t *testing.T) { runUHD(t, false, false) }

// TestMyGoUHDRecovery loses the last fragment of two different P pictures,
// with an explicitly requested IDR and a run of intact pictures in between.
func TestMyGoUHDRecovery(t *testing.T) { runUHD(t, true, false) }

// Keep the fixed-path gates independent. Pressure runs require a real
// transition and the same post-startup checks as uninterrupted playback.
func TestMyGoUHDPressurePlayback(t *testing.T) {
	requireUHDPressure(t)
	runUHD(t, false, true)
}

func requireUHDPressure(t *testing.T) {
	t.Helper()
	if os.Getenv("OGV_TEST_UHD_PRESSURE") != "1" {
		t.Skip("requires sustained renderer pressure on the test GPU")
	}
	if os.Getenv("OGV_DISABLE_SHARED_VIDEO") == "1" {
		t.Fatal("pressure playback requires sharing at session start")
	}
	t.Setenv("OGV_TEST_UHD_STRICT", "1")
}

func runUHD(t *testing.T, gaps, pressure bool) {
	t.Helper()
	if os.Getenv("OGV_TEST_UHD_PLAYBACK") != "1" || os.Getenv("OGV_MYGO_TEST_CLIENT") == "" {
		t.Skip("needs the video build and an interactive Windows GPU desktop")
	}
	src := newUHDSource(t)
	src.gaps = gaps
	src.pressure = pressure
	if v := os.Getenv("OGV_TEST_UHD_SAMPLES"); v != "" && !gaps {
		n, err := strconv.Atoi(v)
		if err != nil || n < uhdMinSamples || n > 300 {
			t.Fatal("OGV_TEST_UHD_SAMPLES must be between 7 and 300")
		}
		src.samples = n
	}
	defer func() { t.Logf("UHD: %d keyframe requests including startup", src.requests.Load()) }()
	runMyGoSource(t, false, false, false, true, nil, src)
	if gaps {
		for i, d := range src.latency {
			if d <= 0 {
				t.Fatalf("UHD: missing keyframe request after lost fragment %d", i+1)
			}
			t.Logf("UHD gap %d: missing P fragment to control request %.2f ms", i+1, float64(d)/float64(time.Millisecond))
		}
	}
}

type uhdSource struct {
	fps      int
	encoder  string // optional label for the generated NVENC source
	samples  int    // optional longer playback soak, never shortens the recovery tests
	gop      [][]byte
	restart  chan time.Time
	requests atomic.Uint32
	gaps     bool
	pressure bool             // require a verified switch, never set by the fixed-path fixtures
	latency  [2]time.Duration // written by play; read after the sender exits
	repair   *uhdRepair
}

func (s *uhdSource) keyframe() {
	s.requests.Add(1)
	select {
	case s.restart <- time.Now():
	default: // the real host also coalesces multiple pending requests
	}
}

func uhdFixtureFPS(t *testing.T) int {
	t.Helper()
	switch os.Getenv("OGV_TEST_UHD_FPS") {
	case "", "144":
		return 144
	case "165":
		return 165
	case "240":
		return 240
	}
	t.Fatal("OGV_TEST_UHD_FPS must be 144, 165 or 240")
	return 0
}

// Build a short sequence with a moving luminance bar once; replay from
// the initial IDR. Unlike a still IDR loop this exercises dependent frames.
func newUHDSource(t *testing.T) *uhdSource {
	t.Helper()
	defer openMyGoFixtureMedia(t)()
	return encodeUHDSource(t)
}

// Caller owns COM and MF. Pixel comparisons can immediately open a
// decoder on this worker without stopping and starting Foundation again.
func encodeUHDSource(t *testing.T) *uhdSource {
	t.Helper()
	fps := uhdFixtureFPS(t)
	enc, err := media.OpenEncoder(uhdWidth, uhdHeight, fps, fps*uhdBitsPerFrame)
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	const area = uhdWidth * uhdHeight
	pix := bytes.Repeat([]byte{128}, area*3/2)
	for i := range area {
		pix[i] = byte(36 + 64*(i/uhdWidth)/uhdHeight)
	}
	stride := uhdWidth * min(12, uhdHeight/fps)
	// A changing, textured stripe creates a fragmented stream rather
	// than a tiny stream of solid-color skips. No source image is read.
	rng := uint32(137)
	src := &uhdSource{fps: fps, restart: make(chan time.Time, 1)}
	enc.ForceKeyFrame()
	until := time.Now().Add(8 * time.Second)
	for step := 0; len(src.gop) < fps && time.Now().Before(until); step++ {
		pos := step % fps * stride
		if step > 0 {
			prev := (step - 1) % fps * stride
			for i := prev; i < prev+stride; i++ {
				pix[i] = byte(36 + 64*(i/uhdWidth)/uhdHeight)
			}
		}
		for i := pos; i < pos+stride; i++ {
			rng = rng*1664525 + 1013904223
			pix[i] = 16 + byte((rng>>24)*220/256)
		}
		au, _ := enc.EncodeNV12(unsafe.Pointer(&pix[0]), len(pix))
		if len(au) > 0 && (len(src.gop) > 0 || sessionHasIDR(au)) {
			src.gop = append(src.gop, au)
		}
		time.Sleep(time.Second / time.Duration(fps))
	}
	if len(src.gop) != fps {
		t.Fatalf("generated %d AUs", len(src.gop))
	}
	var total, dependent int
	for _, au := range src.gop {
		total += len(au)
		if sessionHasNonIDRSlice(au) {
			dependent++
		}
	}
	if dependent == 0 {
		t.Fatal("no dependent frames")
	}
	t.Logf("fixture: %dx%d, %d fps, %d dependent pictures, %d encoded bytes per loop", uhdWidth, uhdHeight, fps, dependent, total)
	return src
}

func (s *uhdSource) play(ctx context.Context, c *net.UDPConn, dst *net.UDPAddr) error {
	if !dst.IP.IsLoopback() {
		return fmt.Errorf("fixture requires loopback")
	}
	ticker := time.NewTicker(time.Second / time.Duration(s.fps))
	defer ticker.Stop()
	var packet [10 + proto.VideoMTU]byte
	at := 0
	nGap := 0
	var lostAt time.Time
	eligible := time.Now().Add(4 * time.Second)
	for i := 0; ; i++ {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
		select {
		case when := <-s.restart:
			at = 0
			if s.repair != nil && nGap > 0 {
				s.repair.gaps[nGap-1].idr = when
			}
			if !lostAt.IsZero() && when.After(lostAt) {
				s.latency[nGap] = when.Sub(lostAt)
				nGap++
				lostAt = time.Time{}
				eligible = when.Add(140 * time.Millisecond)
			} else if nGap == 0 && when.Add(time.Second).After(eligible) {
				eligible = when.Add(time.Second)
			}
		default:
		}
		au := s.gop[at]
		at = (at + 1) % len(s.gop)
		count := (len(au) + proto.VideoMTU - 1) / proto.VideoMTU
		if count == 0 || count > sessionMaxFragments {
			return fmt.Errorf("invalid UHD AU length %d", len(au))
		}
		if err := c.SetWriteDeadline(time.Now().Add(time.Second)); err != nil {
			return err
		}
		// Do not lose an IDR or the frame immediately before one: a
		// complete successor must reveal the gap to the receiver.
		drop := s.gaps && nGap < len(s.latency) && lostAt.IsZero() && time.Now().After(eligible) &&
			count > 1 && !sessionHasIDR(au) && !sessionHasIDR(s.gop[at])
		var gap *uhdRepairGap
		if s.repair != nil && nGap < len(s.repair.gaps) && time.Now().After(eligible) {
			gap = s.planRepairGap(nGap, uint16(i+1), count, au, at)
		}
		for j := 0; j < count; j++ {
			if drop && j == count-1 {
				lostAt = time.Now()
				break
			}
			if count > 32 && j > 0 && j%16 == 0 {
				time.Sleep(time.Millisecond)
			}
			n := copy(packet[10:], au[j*proto.VideoMTU:])
			h := proto.VideoFragHdr{FrameID: uint16(i + 1), FragIdx: uint16(j), FragCount: uint16(count), PayloadLen: uint16(n)}
			copy(packet[:10], h.Marshal())
			if gap != nil && gap.withhold(h.FragIdx, packet[:10+n]) {
				continue
			}
			if _, err := c.WriteToUDP(packet[:10+n], dst); err != nil {
				return err
			}
		}
		if s.repair != nil {
			s.repair.lastFrame = time.Now()
			if gap != nil {
				s.repair.pending.Store(gap) // publish only complete copies, before the successor
				nGap++
				eligible = s.repair.lastFrame.Add(liveDisplayIDRInterval)
			}
		}
	}
}

func (l *mygoFixtureLog) loopbackReadings() []loopbackReading {
	out, _ := l.appendReadings(nil, 0)
	return out
}

// Read only complete, previously unseen lines. Long runs must not reparse
// several minutes of interval JSON every 60 ms on the sender's process.
func (l *mygoFixtureLog) appendReadings(out []loopbackReading, offset int) ([]loopbackReading, int) {
	l.mu.Lock()
	tail := l.buf.Bytes()[offset:]
	n := bytes.LastIndexByte(tail, '\n') + 1
	lines := bytes.Clone(tail[:n])
	l.mu.Unlock()
	for line := range bytes.Lines(lines) {
		data, found := bytes.CutPrefix(line, []byte(loopbackPrefix))
		var r loopbackReading
		if found && json.Unmarshal(data, &r) == nil {
			out = append(out, r)
		}
	}
	return out, offset + n
}

// Observe the actual viewer without keeping a menu open, polling UIA at
// video rate or measuring a repaint of the same frame. Include second 4,
// when the recovery fixture starts losing fragments.
func checkUHDPresentation(t *testing.T, output *mygoFixtureLog, done <-chan struct{}, deadline time.Time, src *uhdSource) {
	t.Helper()
	repair := src.repair
	samples := max(uhdMinSamples, src.samples)
	end := time.NewTimer(time.Until(deadline))
	defer end.Stop()
	tick := time.NewTicker(60 * time.Millisecond)
	defer tick.Stop()
	var data []loopbackReading
	var offset int
	for len(data) < samples {
		select {
		case <-done:
			t.Fatal("session ended during presentation sampling")
		case <-end.C:
			t.Fatalf("only %d/%d loopback readings; check the client build", len(data), samples)
		case <-tick.C:
			data, offset = output.appendReadings(data, offset)
			if repair != nil {
				repair.readings = data
				repair.samples.Store(uint32(len(data)))
			}
		}
	}
	timed := 0
	prev := data[0]
	// A failed path assertion must not hide independent playback failures.
	// Keep the selected gate strict even if the worker switched mid-run.
	if src.pressure {
		if err := checkUHDPressureTrace(data); err != nil {
			t.Error(err)
		}
	} else {
		checkUHDPath(t, data[len(data)-1])
	}
	var merged, steady uint64
	for _, cur := range data {
		if cur.ReadbackSteady > cur.ReadbackMerged {
			t.Fatal("invalid readback breakdown")
		}
		merged += cur.ReadbackMerged
		steady += cur.ReadbackSteady
		if p := cur.Pipeline; p != nil {
			if src.pressure || p.PressureReadback {
				t.Logf("UHD fallback %.2fs active=%t shared=%d NV12=%d boot=%d Hz=%d", float64(cur.ElapsedMS)/1000, p.PressureReadback, p.SharedPresents, p.NV12Presents, p.BootNV12Presents, p.WindowHz)
			}
			if e := p.FirstEviction; e != nil {
				t.Logf("UHD first drop at_ms=%d completed=%d limit=%d warm=%t running_us=%d last_feed_us=%d last_worker_us=%d", e.AtMS, e.Completed, e.Limit, e.Warm, e.InFlightUS, e.LastFeedUS, e.LastWorkerUS)
			}
			if p.BusyMaps > p.Maps || p.Feed.N != p.Worker.N || p.MapWait.N != p.Copy.N {
				t.Fatalf("inconsistent local pipeline sample: %+v", p)
			}
			t.Logf("UHD pipeline %.2fs first_us=%d maps=%d busy=%d pressure=%d IDRs=%d (n:p95/max us) feed=%s worker=%s map=%s nativeCopy=%s unmap=%s handoff=%s render=%s toDXGI=%s",
				float64(cur.ElapsedMS)/1000, p.FirstFeedUS, p.Maps, p.BusyMaps, p.PressureDrops, p.IDRRequests, p.Feed, p.Worker, p.MapWait, p.Copy, p.Unmap, p.Handoff, p.RenderWait, p.ToPresent)
			if p.SharedDepth != 0 {
				t.Logf("UHD shared spike %.2fs depth=%d", float64(cur.ElapsedMS)/1000, p.SharedDepth)
				if p.SharedDepth <= liveQueueDepth || p.SharedDepth > sharedQueueDepth || os.Getenv("OGV_DISABLE_SHARED_VIDEO") == "1" {
					t.Fatalf("invalid shared spike depth: %d", p.SharedDepth)
				}
			}
			if p.SpikeDepth != 0 {
				t.Logf("UHD readback spike %.2fs depth=%d", float64(cur.ElapsedMS)/1000, p.SpikeDepth)
				if p.SpikeDepth <= readbackRegular || p.SpikeDepth > readbackRegular+readbackBurstLimit ||
					os.Getenv("OGV_DISABLE_SHARED_VIDEO") != "1" && !(src.pressure && p.PressureReadback) {
					t.Errorf("invalid spike depth: %d", p.SpikeDepth)
				}
			}
			if p.Skipped != 0 || p.Throttled != 0 || p.ReferenceWaitUS > 0 {
				t.Logf("UHD reference %.2fs skipped=%d throttled=%d max_wait_us=%d", float64(cur.ElapsedMS)/1000, p.Skipped, p.Throttled, p.ReferenceWaitUS)
			}
			if p.Repair != "" {
				t.Logf("UHD repair decision %.2fs result=%s age_us=%d rtt_us=%d", float64(cur.ElapsedMS)/1000, p.Repair, p.RepairAgeUS, p.RepairRTTUS)
			}
		}
	}
	t.Logf("Readback merges during warmup: %d; under steady pressure: %d", merged-steady, steady)
	maxSteady := readbackBurstLimit + int(data[len(data)-1].ElapsedMS)*src.fps/4000
	if merged-steady > 4 || steady > uint64(maxSteady) || (merged > 0 && !src.pressure && os.Getenv("OGV_DISABLE_SHARED_VIDEO") != "1") {
		t.Error("readback optimization outside its admission or budget")
	}
	t.Logf("UHD initial %.2fs totals receive/decode/submit/draw/present = %d/%d/%d/%d/%d; queue=%d; replaced=%d",
		float64(prev.ElapsedMS)/1000, prev.Received, prev.Decoded, prev.Submitted, prev.Drawn, prev.Presented, prev.QueueDrops, prev.Coalesced)
	t.Logf("UHD startup decoder wait P95/max=%.3f/%.3f ms", float64(prev.QueueP95US)/1000, float64(prev.QueueMaxUS)/1000)
	for _, cur := range data[1:] {
		if cur.ElapsedMS <= prev.ElapsedMS || cur.Received < prev.Received || cur.Decoded < prev.Decoded ||
			cur.Submitted < prev.Submitted || cur.Drawn < prev.Drawn || cur.Presented <= prev.Presented || cur.Coalesced < prev.Coalesced ||
			cur.QueueP95US < 0 || cur.QueueP95US > cur.QueueMaxUS || cur.HoldMaxUS < 0 || cur.P95US < 0 || cur.P95US > cur.MaxUS {
			t.Fatalf("missing or invalid presentation: %+v -> %+v", prev, cur)
		}
		if cur.P95US > 0 {
			timed++
		}
		scale := 1000 / float64(cur.ElapsedMS-prev.ElapsedMS)
		rate := func(n uint64) float64 { return float64(n) * scale }
		t.Logf("UHD %.2fs receive/decode/submit/draw/present = %.1f/%.1f/%.1f/%.1f/%.1f fps; queue=%d; replaced=%.1f/s; P95=%.2f ms; max=%.2f ms",
			float64(cur.ElapsedMS)/1000, rate(cur.Received-prev.Received), rate(cur.Decoded-prev.Decoded), rate(cur.Submitted-prev.Submitted), rate(cur.Drawn-prev.Drawn), rate(cur.Presented-prev.Presented), cur.QueueDrops, rate(cur.Coalesced-prev.Coalesced), float64(cur.P95US)/1000, float64(cur.MaxUS)/1000)
		t.Logf("decoder wait P95/max=%.3f/%.3f ms; reorder max=%.3f ms", float64(cur.QueueP95US)/1000, float64(cur.QueueMaxUS)/1000, float64(cur.HoldMaxUS)/1000)
		prev = cur
	}
	if timed == 0 {
		t.Fatal("no measured DXGI intervals")
	}
	// Intentional loss has separate assertions for repair and IDR recovery.
	if os.Getenv("OGV_TEST_UHD_STRICT") == "1" && repair == nil && !src.gaps {
		t.Logf("UHD strict: %d post-startup windows, %d source fps", len(data)-1, src.fps)
		for _, issue := range uhdPlaybackIssues(data, src.fps) {
			t.Errorf("UHD strict: %s", issue)
		}
	}
}

// Never infer the output path from the availability of a texture alone.
func checkUHDPath(t *testing.T, last loopbackReading) bool {
	t.Helper()
	p := last.Pipeline
	if p == nil || p.SharedPresents+p.NV12Presents == 0 {
		t.Fatal("missing DXGI path evidence; rebuild the enhanced client")
	}
	shared := p.SharedPresents > 0
	t.Logf("UHD DXGI shared=%d NV12=%d", p.SharedPresents, p.NV12Presents)
	t.Logf("UHD viewer mode %d Hz; initial NV12 presents=%d", p.WindowHz, p.BootNV12Presents)
	if !expectedUHDPath(p, os.Getenv("OGV_DISABLE_SHARED_VIDEO") != "1") {
		t.Errorf("unexpected or mixed DXGI path (pressure switch=%t)", p.PressureReadback)
	}
	return shared
}

// Only an explicitly marked first image can precede the shared path.
// Never exempt whichever NV12 happens to be first in a trace.
func expectedUHDPath(p *pipelineReading, shared bool) bool {
	if p.PressureReadback {
		return false
	}
	if shared {
		return p.SharedPresents > 0 && p.BootNV12Presents <= 1 && p.NV12Presents == p.BootNV12Presents
	}
	return p.SharedPresents == 0 && p.NV12Presents > 0 && p.BootNV12Presents == 0
}

func (v stageReading) String() string {
	return fmt.Sprintf("%d:%d/%d", v.N, v.P95US, v.MaxUS)
}
