package host

import (
	"bytes"
	"testing"
	"time"
	"unsafe"

	"opengv/internal/media"
	"opengv/internal/proto"
)

func TestStreamSizeCaptureLayout(t *testing.T) {
	for _, tc := range []struct {
		sw, sh int
		tier   uint32
		w, h   int
	}{
		{3840, 2160, 0, 3840, 2160}, // LAN before any request
		{3840, 2160, proto.StreamNative, 3840, 2160},
		{1024, 768, 1080, 1024, 768},
		{3840, 2160, 720, 1280, 720},
		{3440, 1440, 1080, 1920, 802},
		{1440, 3440, 1080, 802, 1920},
		{1366, 768, 720, 1280, 718},
		{1921, 1080, 720, 0, 0},
		{3840, 2160, 721, 0, 0},
	} {
		for _, gpu := range []bool{true, false} {
			calls := 0
			w, h, f := fitStreamCapture(tc.sw, tc.sh, tc.tier, func(w, h int) bool {
				calls++
				if w != tc.w || h != tc.h {
					t.Fatalf("native output %dx%d, want %dx%d", w, h, tc.w, tc.h)
				}
				return gpu
			})
			scaled := w != 0 && (w != tc.sw || h != tc.sh)
			if w != tc.w || h != tc.h || scaled != (f != nil) || !scaled && calls != 0 ||
				scaled && (calls != 1 || f.gpu != gpu || f.sourceW != tc.sw || f.sourceH != tc.sh || f.width != w || f.height != h || f.cpu != nil) {
				t.Fatalf("%+v GPU=%t: %dx%d %+v calls=%d", tc, gpu, w, h, f, calls)
			}
		}
	}
}

func TestStreamSizeTimeoutFallback(t *testing.T) {
	f := &streamScaler{sourceW: 8, sourceH: 4, width: 4, height: 2, gpu: true}
	var pixels [8 * 4 * 4]byte
	p := unsafe.Pointer(&pixels[0])
	nv := media.Frame{P: p, Len: 4 * 2 * 3 / 2, NV12: true}
	if got := f.fit(nv); got != nv || f.cpu != nil {
		t.Fatal("scaled NV12 was copied or scaled twice")
	}
	for _, bad := range []media.Frame{
		{}, {P: p, NV12: true, Len: 8 * 4 * 3 / 2}, {P: p, Len: 4 * 2 * 4},
		{P: p, Len: len(pixels) - 1}, {P: p, Len: len(pixels) + 1},
		{P: p, Len: len(pixels), Timeout: true}, {P: p, NV12: true, Len: nv.Len, Lost: true},
	} {
		if f.accepts(bad) || f.fit(bad).P != nil || f.cpu != nil {
			t.Fatalf("credited malformed LastFrame %+v", bad)
		}
	}
	// A GPU setup failure must not admit even a correctly sized NV12 loan.
	unavailable := *f
	unavailable.gpu = false
	if unavailable.accepts(nv) {
		t.Fatal("unregistered NV12 accepted")
	}

	bgra := media.Frame{P: p, Len: len(pixels)}
	fill := func(offset byte) {
		for i := range 8 * 4 {
			copy(pixels[4*i:], []byte{byte(i%8)*10 + offset, byte(i/8) * 20, byte(i) * 2, 255})
		}
	}
	check := func(fr media.Frame, offset byte) {
		t.Helper()
		if fr.P == nil || fr.P == p || fr.NV12 || fr.Len != 4*2*4 || f.gpu {
			t.Fatalf("fallback layout %+v GPU=%t", fr, f.gpu)
		}
		for i, c := range unsafe.Slice((*[4]byte)(fr.P), 8) {
			x, y := i%4, i/4
			want := [4]byte{byte(20*x+5) + offset, byte(40*y + 10), byte(32*y + 4*x + 9), 255}
			if c != want {
				t.Fatalf("pixel %d = %v, want %v", i, c, want)
			}
		}
	}
	fill(0)
	first := f.fit(bgra)
	check(first, 0)
	// DXGI may reuse the address for a coalesced acquisition never offered
	// to the encoder. Re-read that frame, not the previous scaled scratch.
	pacing, at := primeStream(t)
	tag := pacing.latest
	fill(80)
	if pacing.choose(at.Add(stillPoll), false, true, frameDamage{}, false, true, false) != replayFrame || !f.accepts(bgra) {
		t.Fatal("cached BGRA not replayable for an IDR")
	}
	pacing.cached(at.Add(stillPoll))
	replayed := f.fit(bgra)
	check(replayed, 80)
	if pacing.latest != tag || replayed.P != first.P || f.accepts(nv) {
		t.Fatal("timeout changed tag, reallocated scratch or allowed a stale GPU texture")
	}
	if n := testing.AllocsPerRun(10, func() { f.fit(bgra) }); n != 0 {
		t.Fatalf("steady BGRA scaling allocated %g times per frame", n)
	}
	old := f.cpu.scratch
	if f.fit(nv).P != nil || !bytes.Equal(old, make([]byte, len(old))) || f.cpu != nil {
		t.Fatal("old pixels survived invalidation")
	}
	// A pending resize must never submit the old layout to a new encoder.
	s := session{streamScale: f, capW: 8, capH: 4, nvenc: true}
	if b, seq := s.encodeVideo(bgra, false); b != nil || seq != 0 || !s.nvenc || f.cpu != nil {
		t.Fatal("mismatched encoder layout was submitted")
	}
}

func TestStreamSizeMFBoundary(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		dirty, restart, fail bool
	}{
		{"bgra", false, false, false},
		{"bgra-and-avc", true, false, false},
		{"avc-reopen-failed", true, true, false},
		{"dirty-mft-unavailable", true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := remoteProfile(t)
			s.capW, s.capH = 1920, 802
			s.enc = &media.Encoder{}
			s.pacing, _ = primeStream(t)
			s.pacing.allowTail = true
			tag := s.pacing.latest
			s.nvenc, s.nvencTried, s.fallbackDirty = true, true, tc.dirty
			s.activeCodec, s.codecKey, s.idrSeen = proto.AV1, true, true
			s.lastEncoder, s.videoTailV1 = "AV1", 27
			s.onlyAVC.Store(true)
			if tc.restart && !s.prepareAVCRestart() {
				t.Fatal("AVC restart not armed")
			}
			calls := 0
			ok := s.fallbackToMF(func(w, h, fps, kbps int) (*media.Encoder, error) {
				calls++
				if w != 1920 || h != 802 || fps != 30 || kbps != 8000 || s.nvenc {
					t.Fatalf("wrong standby layout/profile: %dx%d %d/%d", w, h, fps, kbps)
				}
				if tc.fail {
					return nil, denied
				}
				return &media.Encoder{}, nil
			})
			if ok == tc.fail || (s.enc == nil) != tc.fail || tc.dirty != (calls == 1) || s.fallbackDirty ||
				s.nvenc || s.activeCodec != 0 || s.codecKey || s.idrSeen || !s.needsIDR || s.videoTailV1 != 0 || s.lastEncoder != "" {
				t.Fatal("failed to fence NVENC, flush dirty MF or demand a new IDR")
			}
			if ok {
				s.pacing.cached(time.Now())
				if !s.nvencTried || !s.pacing.tailOnly || s.pacing.latest == tag || !s.pacing.pending {
					t.Fatal("stale NVENC attribution or missing hardware MF tail")
				}
			}
		})
	}
}

// Stand in for opening DXGI/MFT, retaining real fit, encoder boundary and
// teardown semantics. Never invoke native Close on a synthetic encoder.
func openTestStream(t *testing.T, s *session, sw, sh int) {
	t.Helper()
	s.enc = nil
	s.closePipeline()
	w, h, scale := fitStreamCapture(sw, sh, s.streamTier, func(int, int) bool { return true })
	if err := s.openProfileEncoder(w, h, func(int, int, int, int) (*media.Encoder, error) {
		return &media.Encoder{}, nil
	}); err != nil {
		t.Fatal(err)
	}
	s.streamScale = scale
}

func TestStreamSizeTransaction(t *testing.T) {
	for _, tc := range []struct {
		name             string
		before, tier     uint32
		attempt, restore string
		want             uint32
	}{
		{"grow-from-source", 720, 1080, "ok", "", proto.DisplaySwitchApplied},
		{"native", 1080, proto.StreamNative, "ok", "", proto.DisplaySwitchApplied},
		{"restore-unset-tier", 0, 720, "fail", "ok", proto.DisplaySwitchRestored},
		{"restore-scaled", 1080, 720, "fail", "ok", proto.DisplaySwitchRestored},
		{"unexpected-layout", 1080, 720, "changed", "ok", proto.DisplaySwitchRestored},
		{"same-output-different-source", 1080, 720, "same-fit", "ok", proto.DisplaySwitchRestored},
		{"both-failed", 1080, 720, "fail", "fail", 0},
		{"bad-restore", 1080, 720, "fail", "changed", 0},
		{"same-output-bad-restore", 1080, 720, "fail", "same-fit", 0},
		{"cancel", 1080, 720, "stop", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, l := remoteProfile(t)
			s.desktop.relayMaxKbps = 0
			s.streamTier, s.displaySwitchV1 = tc.before, true
			s.dispIdx, s.devName, s.frameID = 1, "panel", 65535
			d := media.Display{DeviceName: "panel", X: -3440, Width: 3440, Height: 1440}
			s.inputDisplay, s.heldBtn = d, map[int]bool{1: true}
			key := heldKey{vk: 'W', scan: 17}
			mouse := proto.InputEvent{P1: 1537, P2: 800}
			s.heldKey = map[heldKeyID]heldKey{key.id(): key}
			s.mouseRelative, s.mouseTarget = true, mouse
			openTestStream(t, s, 3440, 1440)
			oldW, oldH := s.capW, s.capH
			var old []byte
			if s.streamScale != nil {
				old = []byte{1, 2, 3}
				s.streamScale.cpu = &webInviteFrames{scratch: old}
			}
			s.pacing, _ = primeStream(t)
			s.activeCodec, s.codecKey, s.idrSeen, s.needsIDR = proto.HEVC, true, true, false
			s.videoTailV1, s.ackedSwitchID, s.ackedDisplay = 19, 3, 1
			req := proto.DisplaySwitchRequest{ID: 4, Index: 1, Tier: tc.tier}
			calls := 0
			ok := s.resizeStream(req, func(name string, _ int, _ time.Duration) bool {
				calls++
				mode, tier := tc.attempt, tc.tier
				if calls == 2 {
					mode, tier = tc.restore, tc.before
				}
				if name != "panel" || s.streamTier != tier || mode == "" || calls > 2 || len(l.messages) != 0 {
					t.Fatal("unexpected reopen or premature reply")
				}
				switch mode {
				case "ok":
					openTestStream(t, s, 3440, 1440)
				case "changed":
					openTestStream(t, s, 1920, 1080)
				case "same-fit":
					openTestStream(t, s, 2580, 1080) // same aspect, different physical rect
					if w, h := proto.FitStream(3440, 1440, tier); w != s.capW || h != s.capH {
						t.Fatal("test needs equal output dimensions")
					}
				default:
					s.enc = nil
					s.closePipeline()
					s.stop.Store(mode == "stop")
					return false
				}
				return true
			})
			if s.frameID != 65535 || s.dispIdx != 1 || s.devName != "panel" || s.inputDisplay != d ||
				!s.heldBtn[1] || s.heldKey[key.id()] != key || !s.mouseRelative || s.mouseTarget != mouse ||
				!bytes.Equal(old, make([]byte, len(old))) {
				t.Fatal("resize mutated the physical/input binding, rewound frame ID or kept old pixels")
			}
			if tc.attempt != "ok" && tc.restore != "ok" {
				if ok || len(l.messages) != 0 || s.ackedSwitchID != 3 || s.streamTier != tc.before {
					t.Fatal("published a nonexistent stream")
				}
				return
			}
			if !ok || len(l.messages) != 1 || l.messages[0].Type != proto.CtrlDisplaySwitched || s.lastStreamResize.IsZero() {
				t.Fatal("missing resize receipt or cooldown")
			}
			w, h, tier := oldW, oldH, tc.before
			if tc.want == proto.DisplaySwitchApplied {
				w, h = proto.FitStream(3440, 1440, tc.tier)
				tier = tc.tier
			}
			got, err := proto.ParseDisplaySwitchResult(l.messages[0].Payload)
			want := proto.DisplaySwitchResult{ID: 4, Index: 1, Status: tc.want, Width: uint32(w), Height: uint32(h), FirstFrame: 65535}
			if err != nil || got != want || s.streamTier != tier || s.ackedSwitchID != 4 || s.ackedDisplay != 1 {
				t.Fatalf("receipt %+v (%v), want %+v; tier=%d", got, err, want, s.streamTier)
			}
			if s.activeCodec != 0 || s.codecKey || !s.needsIDR || s.idrSeen || s.videoTailV1 != 0 || s.pacing.pending || s.pacing.latest != s.pacing.sourceBase {
				t.Fatal("new stream inherited old decoder or tail")
			}
		})
	}
}

func TestStreamSizeRejected(t *testing.T) {
	for _, why := range []string{"wrong-display", "invalid-tier", "same-size", "cooldown", "unknown-device", "legacy", "watch", "invite"} {
		t.Run(why, func(t *testing.T) {
			s, l := remoteProfile(t)
			s.displaySwitchV1, s.devName, s.streamTier = true, "panel", 1080
			openTestStream(t, s, 3840, 2160)
			s.ackedSwitchID, s.videoTailV1, s.needsIDR = 22, 19, false
			req := proto.DisplaySwitchRequest{ID: 23, Tier: 720}
			switch why {
			case "wrong-display":
				req.Index = 1
			case "invalid-tier":
				req.Tier = 123
			case "same-size":
				req.Tier = 1080
			case "cooldown":
				s.lastStreamResize = time.Now()
			case "unknown-device":
				s.devName = ""
			case "legacy":
				s.displaySwitchV1 = false
			case "watch":
				s.watchOnly = true
			case "invite":
				s.h.webInvite = true
			}
			prior := s.streamScale
			if !s.resizeStream(req, func(string, int, time.Duration) bool { t.Fatal("unexpected reopen"); return false }) || len(l.messages) != 1 {
				t.Fatal("no rejection")
			}
			got, err := proto.ParseDisplaySwitchResult(l.messages[0].Payload)
			if err != nil || got.ID != req.ID || got.Status != proto.DisplaySwitchRejected || s.ackedSwitchID != 22 || s.videoTailV1 != 19 || s.streamTier != 1080 || s.streamScale != prior || s.needsIDR {
				t.Fatalf("rejection disturbed playing stream: %+v (%v)", got, err)
			}
		})
	}
}
