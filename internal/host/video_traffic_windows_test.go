//go:build ogv_traffic_test

package host

import (
	"bytes"
	"context"
	"math"
	"net"
	"os"
	"os/exec"
	"runtime"
	"testing"
	"time"

	"opengv/internal/media"
	"opengv/internal/proto"
)

// The first NVENC submit can lazily open the host log. Close that
// handle before Windows tries to remove the test working directory.
func isolateTrafficLog(t *testing.T) {
	t.Helper()
	t.Chdir(t.TempDir())
	t.Cleanup(log.Close)
}

// Opt-in. Capture events and source time are synthetic. The scheduler,
// NVENC, capture receipts, codec envelope and UDP packetizer are real.
// Packets go to a byte counter, never a socket. The encoder process has
// no access to a duplication surface.
func TestNVTraffic(t *testing.T) {
	if os.Getenv("OGV_TEST_NV_TRAFFIC") != "1" {
		t.Skip("set OGV_TEST_NV_TRAFFIC=1 for the private-texture NVENC matrix")
	}
	isolateTrafficLog(t)
	uhd := os.Getenv("OGV_TEST_NV_TRAFFIC_4K") == "1"
	for _, codec := range []string{"h264", "hevc", "av1"} {
		for _, scene := range []string{"idle", "repeat", "patch", "sparse", "pulse", "motion", "input"} {
			t.Run(codec+"/"+scene, func(t *testing.T) {
				run := trafficCase{codec: codec, scene: scene, uhd: uhd, seconds: 4}
				base := measureTraffic(t, run)
				run.paced = true
				paced := measureTraffic(t, run)
				switch scene {
				case "repeat", "patch", "sparse", "pulse":
					if paced.frames >= base.frames || paced.sent >= base.sent {
						t.Fatalf("no reduction: %+v vs %+v", paced, base)
					}
					if scene == "sparse" && (paced.lastFrames > 7 || paced.finalTickBytes == 0 || paced.refreshes != 0) {
						t.Fatalf("unbounded repeats or missing final change: %+v", paced)
					}
					if scene == "pulse" && (paced.lastFrames > 9 || paced.finalTickBytes == 0 || paced.refreshes != 0) {
						t.Fatalf("unbounded pulse repeats or missing final change: %+v", paced)
					}
				case "idle":
					if base.frames+paced.frames != 0 {
						t.Fatal("idle timeouts manufactured pictures")
					}
				default:
					if base.frames != paced.frames || base.frames == 0 {
						t.Fatal("lost interactive frames")
					}
				}
			})
		}
	}
}

// Pacing is enabled on both paths. An older peer still needs the original
// periodic refresh even when the NV12 texture never changes.
func TestNVTrafficKeyInterval(t *testing.T) {
	if os.Getenv("OGV_TEST_NV_TRAFFIC") != "1" {
		t.Skip("set OGV_TEST_NV_TRAFFIC=1 for the private-texture NVENC matrix")
	}
	isolateTrafficLog(t)
	for _, codec := range []string{"h264", "hevc", "av1"} {
		t.Run(codec, func(t *testing.T) {
			run := trafficCase{codec: codec, scene: "repeat", uhd: os.Getenv("OGV_TEST_NV_TRAFFIC_4K") == "1", paced: true, legacy: true, seconds: 32}
			legacy := measureTraffic(t, run)
			run.legacy = false
			lan := measureTraffic(t, run)
			if legacy.refreshes != 3 || lan.refreshes != 1 || lan.frames >= legacy.frames || lan.sent >= legacy.sent {
				t.Fatalf("unexpected refreshes or no reduction: legacy=%+v LAN=%+v", legacy, lan)
			}
			mbps := func(n int) float64 { return float64(n) * 8 / 1e6 }
			t.Logf("REPAINT_KEYS codec=%s uhd=%t seconds=32 legacy_frames=%d lan_frames=%d legacy_mbps=%.5f lan_mbps=%.5f legacy_11th=%.5f lan_11th=%.5f legacy_31st=%.5f lan_31st=%.5f",
				codec, run.uhd, legacy.frames, lan.frames, mbps(legacy.sent)/32, mbps(lan.sent)/32,
				mbps(legacy.eleventh), mbps(lan.eleventh), mbps(legacy.thirtyFirst), mbps(lan.thirtyFirst))
		})
	}
}

type trafficCase struct {
	codec, scene       string
	uhd, paced, legacy bool
	pointer            bool // one position-only acquisition before the visible click
	seconds            int
}

type trafficTotals struct {
	refreshes, eleventh, thirtyFirst              int
	frames, encoded, sent, lastSecond, lastFrames int
	finalTickBytes                                int // zero if the last source tick was never sent
}

func measureTraffic(t *testing.T, run trafficCase) trafficTotals {
	t.Helper()
	return recordTraffic(t, run, nil)
}

func recordTraffic(t *testing.T, run trafficCase, observe func(int, []byte)) trafficTotals {
	t.Helper()
	codec, scene, uhd, enabled, seconds := run.codec, run.scene, run.uhd, run.paced, run.seconds
	w, h, fps, kbps := 1920, 1080, 60, 15000
	sparse := scene == "sparse" || scene == "pulse"
	texture := map[string]string{"idle": "still", "repeat": "still", "motion": "motion", "patch": "patch", "sparse": "patch", "pulse": "patch", "input": "patch"}[scene]
	sceneID := map[string]int{"patch": 1, "motion": 2}[texture]
	id := map[string]byte{"hevc": proto.HEVC, "av1": proto.AV1}[codec]
	if uhd {
		w, h, fps, kbps = 3840, 2160, 144, 60000
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	capture := &media.Capture{}
	defer capture.Close()
	var totals trafficTotals
	var stream bytes.Buffer
	verify := os.Getenv("OGV_TEST_NV_VERIFY") == "1"
	s := session{h: &Host{localAssistance: true}, limitedAssist: true, cap: capture, enc: &media.Encoder{}, vidAddr: &net.UDPAddr{}, codecMask: id, repair: &videoRepairSender{}}
	if run.legacy {
		s.repair = nil
	}
	s.h.fps.Store(int32(fps))
	s.h.bitrate.Store(int32(kbps))
	p := &s.pacing
	p.start(enabled, false, false)
	p.latest = 1 << 32
	activity := media.FrameActivity{Width: w, Height: h, Known: true, NewContent: true, Bounds: [4]int32{0, 0, int32(w), int32(h)}}
	if texture == "patch" {
		x, y := int32(w/2), int32(h/2)
		activity.Bounds = [4]int32{x - 32, y - 12, x + 32, y + 12}
	}
	// Share the source crop, not the scripted schedule: motion and patch
	// still use the ordinary four-second loop and its no-skip/tail rules.
	trace := trafficTransition{run: run, fps: fps, full: activity}
	var mix *trafficTransition
	if scene == "transition" || scene == "wake" || scene == "flash" {
		mix = &trace
	}
	nativeY := mix != nil || scene == "motion"
	var firstBytes int
	start := time.Unix(1, 0)
	lastKey := start
	submit := func(i int, force bool) {
		t.Helper()
		frame := capture.LastFrame()
		if frame.P == nil || !frame.NV12 || frame.Len != w*h*3/2 {
			t.Fatal("invalid cached NV12 surface")
		}
		if verify && (nativeY || texture == "patch") {
			// Record only submissions, including the IDR and any cached tail.
			// A paced output's ordinal is not its source tick.
			trace.record(i, frame)
		}
		data, receipt := s.encodeVideo(frame, force)
		key := s.codecKey
		if s.activeCodec != id || !s.nvenc || len(data) == 0 || enabled != p.enabled || enabled && receipt != p.latest || !enabled && receipt != 0 || (force && !key) {
			t.Fatalf("frame %d: codec=%d bytes=%d key=%t receipt=%d current=%d err=%s", i, s.activeCodec, len(data), key, receipt, p.latest, media.NvencErr())
		}
		if verify {
			stream.Write(data)
		}
		packed := proto.PackVideo(id, key, data)
		if got, k, body := proto.UnpackVideo(packed); got != id || k != key || len(body) != len(data) {
			t.Fatalf("frame %d: wrong codec or key", i)
		}
		wantTail := uint32(s.frameID) + 1
		sent := 0
		ok := s.sendUDPFragments(packed, func(d []byte, _ *net.UDPAddr) (int, error) {
			if observe != nil {
				observe(i, d)
			}
			sent += len(d)
			return len(d), nil
		})
		if !ok || !p.written(receipt) {
			t.Fatalf("frame %d not credited", i)
		}
		if mix != nil && (p.pending || s.videoTailV1 != wantTail) {
			t.Fatalf("frame %d: pending=%t watermark=%d want=%d", i, p.pending, s.videoTailV1, wantTail)
		}
		if key {
			lastKey = start.Add(time.Duration(i) * time.Second / time.Duration(fps))
			p.keyWritten()
		}
		if i == 0 {
			firstBytes = sent
			return
		}
		totals.frames++
		totals.encoded += len(data)
		totals.sent += sent
		if key {
			totals.refreshes++
		}
		if i >= 10*fps && i < 11*fps {
			totals.eleventh += sent
		}
		if i >= 30*fps && i < 31*fps {
			totals.thirtyFirst += sent
		}
		if i > (seconds-1)*fps {
			totals.lastSecond += sent
			totals.lastFrames++
		}
		if i == seconds*fps {
			totals.finalTickBytes = sent
		}
	}
	for i := 0; i <= seconds*fps; i++ {
		at := start.Add(time.Duration(i) * time.Second / time.Duration(fps))
		if mix != nil {
			switch scene {
			case "wake":
				mix.wake(t, &s, i, at, lastKey, submit)
			case "flash":
				mix.flash(t, &s, i, at, submit)
			default:
				mix.step(t, &s, i, at, lastKey, submit)
			}
			continue
		}
		fresh := i == 0 || scene != "idle"
		var change frameDamage
		// The same rectangle is dirty every acquisition, but changes
		// only at onset, every half-second and at the final dark tick.
		duplicate := i > 0 && scene == "repeat"
		index := i
		if sparse && i > 0 && i < seconds*fps {
			index = 1 + i/(fps/2)
			duplicate = i > 1 && i%(fps/2) != 0
			if scene == "pulse" {
				// Exactly one bright tick every half second, then back
				// to the same background until the next pulse.
				index = 2
				if i%(fps/2) == 0 {
					index = 1
				}
				duplicate = i > 1 && i%(fps/2) > 1
			}
		}
		if fresh {
			identical, ok := media.TestRepaint(uhd, sceneID, index, enabled)
			if !ok || identical != (enabled && duplicate) {
				t.Fatalf("texture evidence at %d: ok=%t identical=%t", i, ok, identical)
			}
			activity.Identical = identical
			change = s.pacingDamage(activity)
		}
		if scene == "input" {
			s.videoInput.Store(true)
		}
		input := s.videoInteraction(change)
		periodic := s.periodicKeyDue(at, lastKey, change, input)
		switch p.choose(at, fresh, !fresh, change, input, i == 0, periodic) {
		case offerFrame:
			submit(i, i == 0 || periodic)
		case skipFrame:
			if fresh && (!enabled || scene == "motion" || scene == "input" || sparse && !duplicate || i == 0) {
				t.Fatalf("lost frame %d", i)
			}
		default:
			t.Fatalf("unexpected replay at %d", i)
		}
	}
	// Charge a trailing update to the last second, even if replayed just
	// outside the window. The patch is dark only on this last capture.
	tail := p.pending
	if tail {
		tag := p.latest
		if (scene != "patch" && mix == nil) || p.choose(start.Add(time.Duration(seconds)*time.Second+stillPoll), false, true, frameDamage{}, false, false, false) != replayFrame {
			t.Fatal("tail was not replayed")
		}
		submit(seconds*fps, false)
		if p.latest != tag {
			t.Fatal("tail replay changed the capture tag")
		}
	}
	if p.pending || p.choose(lastKey.Add(40*time.Second), false, true, frameDamage{}, false, false, true) != skipFrame {
		t.Fatal("extra idle frame")
	}
	// Use the last committed surface for an in-session AVC restart.
	if enabled && id != 0 && scene == "patch" {
		before := p.latest
		s.onlyAVC.Store(true)
		data, receipt := s.encodeVideo(capture.LastFrame(), false)
		if !s.nvenc || s.activeCodec != 0 || !proto.HasAnnexBIDR(data) || receipt == before || receipt != p.latest || !p.written(receipt) || p.pending {
			t.Fatal("fallback did not produce an independent, attributable AVC IDR")
		}
	}
	if verify {
		crop, size := "crop=16:8", 128
		if nativeY {
			crop, size = transitionCrop()
		}
		format := map[string]string{"h264": "h264", "hevc": "hevc", "av1": "obu"}[codec]
		decode := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-xerror", "-f", format, "-i", "pipe:0", "-vf", crop+",settb=1/25,setpts=N", "-fps_mode", "passthrough", "-pix_fmt", "gray", "-f", "rawvideo", "pipe:1")
		decode.Stdin = &stream
		decode.Stderr = os.Stderr
		pixels, err := decode.Output()
		if err != nil || len(pixels) != (1+totals.frames)*size {
			t.Fatalf("decoded %d frames, want %d: %v", len(pixels)/size, 1+totals.frames, err)
		}
		if mix != nil {
			switch scene {
			case "wake":
				mix.checkWake(t, pixels)
			case "flash":
				mix.checkFlash(t, pixels)
			default:
				mix.checkPixels(t, pixels)
			}
		}
		if scene == "motion" {
			trace.checkMotion(t, pixels)
		}
		if texture == "patch" {
			trace.checkPatchTraffic(t, pixels, size)
		}
	}
	t.Logf("NV_TRAFFIC codec=%s scene=%s fps=%d target_kbps=%d paced=%t first_B=%d seconds=%d frames=%d encoded_kbps=%.3f sent_kbps=%.3f final_kbps=%.3f final_frames=%d tail=%t decoded=%t legacy=%t pointer=%t",
		codec, scene, fps, kbps, enabled, firstBytes, seconds, totals.frames, float64(totals.encoded)*.008/float64(seconds), float64(totals.sent)*.008/float64(seconds), float64(totals.lastSecond)*.008, totals.lastFrames, tail, verify, run.legacy, run.pointer)
	return totals
}

// Use the transition pan's relative MAE evidence on native Y, not an absolute
// quality target. The first motion picture also has to beat holding the IDR.
func (m *trafficTransition) checkMotion(t *testing.T, pixels []byte) {
	t.Helper()
	const size = transitionW * transitionH
	n := m.run.seconds * m.fps
	if len(m.refs) != n+1 || len(pixels) != (n+1)*size {
		t.Fatalf("incomplete motion: %d references, %d decoded bytes, want IDR + %d pictures", len(m.refs), len(pixels), n)
	}
	mae := func(a, b []byte) float64 {
		var sum float64
		for i, v := range a {
			sum += math.Abs(float64(v) - float64(b[i]))
		}
		return sum / float64(len(a))
	}
	worst, margin := 0.0, math.Inf(1)
	for j, ref := range m.refs {
		if ref.tick != j || len(ref.y) != size {
			t.Fatalf("motion output %d: source tick %d, crop bytes %d", j, ref.tick, len(ref.y))
		}
		if j == 0 {
			continue
		}
		got, prev := pixels[j*size:(j+1)*size], pixels[(j-1)*size:j*size]
		current := mae(got, ref.y)
		stale, held := mae(got, m.refs[j-1].y), mae(prev, ref.y)
		if current >= stale || current >= held {
			t.Fatalf("motion tick %d: current MAE %.3f, stale %.3f, held %.3f", j, current, stale, held)
		}
		worst = max(worst, current)
		margin = min(margin, stale-current, held-current)
	}
	t.Logf("NV_MOTION_Y codec=%s fps=%d paced=%t frames=%d worst_mae=%.3f min_margin=%.3f",
		m.run.codec, m.fps, m.run.paced, n, worst, margin)
}

func (m *trafficTransition) checkPatchTraffic(t *testing.T, pixels []byte, size int) {
	t.Helper()
	run, fps, refs := m.run, m.fps, m.refs
	last := run.seconds * fps
	if len(refs) < 2 || len(pixels) != len(refs)*size || refs[0].tick != 0 || refs[len(refs)-1].tick != last {
		t.Fatalf("incomplete patch: %d references, %d decoded bytes, want final tick %d", len(refs), len(pixels), last)
	}
	if pixels[len(pixels)-1] > 65 || pixels[len(pixels)-size-1] < 95 {
		t.Fatal("final changed pixels did not arrive")
	}
	// Independent fixture oracle: the patch is uniform, except that tick
	// zero is the unmodified backdrop and is never a brightness sample.
	sourceY := func(tick int) byte {
		if tick == last {
			return 32
		}
		bright := tick%2 == 1
		switch run.scene {
		case "sparse":
			bright = tick/(fps/2)%2 == 0
		case "pulse":
			bright = tick%(fps/2) == 0
		}
		if bright {
			return 220
		}
		return 140
	}
	// Use the same active window on both paths: from stillArm after the
	// first change (tick 1) up to, but excluding, the final dark update.
	// At 60 Hz, sampling every twelfth tick used to show only one state.
	// Distinguish a selection problem from an error in decoded pictures.
	first := 1 + int((stillArm*time.Duration(fps)+time.Second-1)/time.Second)
	var source, sent, decoded [256]int
	for tick := first; tick < last; tick++ {
		source[sourceY(tick)]++
	}
	var finalY byte
	var finalGray int
	for j := 1; j < len(refs); j++ {
		ref := refs[j]
		if ref.tick <= refs[j-1].tick || ref.tick > last || len(ref.y) != transitionW*transitionH {
			t.Fatalf("patch output %d: invalid source tick %d or crop bytes %d", j, ref.tick, len(ref.y))
		}
		y := ref.y[transitionH/2*transitionW+transitionW/2]
		if want := sourceY(ref.tick); y != want {
			t.Fatalf("patch output %d tick %d: submitted Y=%d, want %d", j, ref.tick, y, want)
		}
		// Preserve the sparse/pulse thresholds for FFmpeg's range-expanded
		// 16x8 gray crop. Values in the gaps match no valid fixture level.
		var sum int
		for _, v := range pixels[j*size : (j+1)*size] {
			sum += int(v)
		}
		mean := sum / size
		var level byte
		switch {
		case mean <= 65:
			level = 32
		case mean >= 100 && mean <= 180:
			level = 140
		case mean >= 190:
			level = 220
		}
		if level != y {
			t.Fatalf("patch output %d tick %d: decoded gray=%d, submitted Y=%d", j, ref.tick, mean, y)
		}
		if ref.tick == last {
			finalY, finalGray = y, mean
		} else if ref.tick >= first {
			sent[y]++
			decoded[level]++
		}
	}
	if run.scene == "patch" && min(decoded[140], decoded[220]) < 4 {
		t.Fatalf("active indicator locked to one brightness: dim=%d bright=%d", decoded[140], decoded[220])
	}
	t.Logf("NV_PATCH_Y codec=%s scene=%s fps=%d paced=%t active_first_tick=%d active_src_140=%d active_src_220=%d active_sent_140=%d active_sent_220=%d active_dec_140=%d active_dec_220=%d final_tick=%d final_src_y=%d final_gray=%d",
		run.codec, run.scene, fps, run.paced, first, source[140], source[220], sent[140], sent[220], decoded[140], decoded[220], last, finalY, finalGray)
}
