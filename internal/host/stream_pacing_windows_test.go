package host

import (
	"context"
	"os"
	"runtime"
	"testing"
	"time"
	"unsafe"

	"opengv/internal/media"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

type pacedTestLink struct {
	*stubLink
	err error
}

func (l *pacedTestLink) WriteVideoFrame(context.Context, uint16, []byte) error { return l.err }

func TestPreviewTransportAndInputGate(t *testing.T) {
	s, _ := newShutdownSession(false)
	pressShutdownInputs(s)
	if !s.videoInput.Swap(false) {
		t.Fatal("admitted input did not wake video")
	}
	s.applyInput(proto.InputEvent{Type: proto.InKey, P1: 13, P2: 28, P4: 1})
	s.applyInput(proto.InputEvent{Type: proto.InMouseBtn, P1: 1})
	if !s.videoInput.Swap(false) {
		t.Fatal("end of a short interaction did not wake video")
	}
	s.stopInput()
	pressShutdownInputs(s)
	if s.videoInput.Load() {
		t.Fatal("revoked input still woke video")
	}
	watch, _ := newShutdownSession(true)
	pressShutdownInputs(watch)
	if watch.videoInput.Load() {
		t.Fatal("watch session admitted a wake event")
	}
	s.pacing, _ = primeStream(t)
	link := &pacedTestLink{stubLink: newStubLink(), err: nat.ErrDesktopBackpressure}
	s.desktop = &desktopMediaLink{ctx: t.Context(), peer: link}
	if s.sendFragments([]byte{1}) || !s.requestIDR.Load() || !s.pacing.pending || s.frameID != 1 {
		t.Fatal("backpressured frame looked delivered")
	}
	link.err = nil
	if !s.sendFragments([]byte{1}) || s.frameID != 2 {
		t.Fatal("local transport success not reported")
	}
	s.pacing.written(s.pacing.latest)
	if s.pacing.pending {
		t.Fatal("confirmed latest output still pending")
	}
	s.desktop = nil
	if s.sendFragments([]byte{1}) {
		t.Fatal("unregistered LAN peer looked delivered")
	}
}

func TestPreviewBusyCaptureAndDelayedTail(t *testing.T) {
	for _, fps := range []int32{15, 30, 60, 144, 240} {
		var p streamPacing
		p.start(false, false, false)
		var cadence captureCadence
		now := time.Unix(1, 0)
		step := time.Second / time.Duration(fps)
		for i := 0; i < int(fps)*2; i++ {
			// One slow encode, then normal work. Neither a catch-up burst nor
			// extra throttling is appropriate for a busy desktop.
			work := step / 3
			if i == int(fps) {
				work = 3 * step
			}
			ready := now.Add(work)
			next := ready.Add(cadence.reserve(ready, fps))
			old := p.latest
			if i > 0 && next.Sub(now) != max(work, step) {
				t.Fatalf("%d FPS: unexpected gap %v", fps, next.Sub(now))
			}
			now = next
			if p.choose(now, true, false, frameDamage{tiny: tinyFixture}, false, false, false) != offerFrame {
				t.Fatalf("%d FPS: default path dropped fresh capture %d", fps, i)
			}
			if i > 0 && (!p.written(old) || !p.pending) {
				t.Fatal("one-frame-late MFT output retired the latest capture")
			}
		}
		last := p.latest
		at := now.Add(cadence.reserve(now, fps)).Add(time.Duration(p.captureWaitMS(false)) * time.Millisecond)
		if at.Sub(now) > step+stillPoll || p.choose(at, false, true, frameDamage{}, false, false, false) != replayFrame {
			t.Fatalf("%d FPS: missing or late tail after %v", fps, at.Sub(now))
		}
		p.cached(at)
		if p.latest != last || !p.written(last) || p.choose(at.Add(time.Second), false, true, frameDamage{}, false, false, true) != skipFrame {
			t.Fatal("confirmed frozen picture was retagged or replayed again")
		}
	}
}

// Exercise the production decision/encoder/write path with synthetic DXGI
// hints and in-memory transport, then check decoded pixels rather than counts.
// No screen capture, input injection, account, or device setup is involved.
func TestPreviewH264FrozenPixels(t *testing.T) {
	if os.Getenv("OGV_TEST_MEDIA_CODEC") != "1" {
		t.Skip("set OGV_TEST_MEDIA_CODEC=1 to exercise Windows H.264")
	}
	for _, tc := range []struct {
		name        string
		preferD3D11 bool
		preview     bool
	}{
		{"compatibility", false, true},
		{"prefer-D3D11", true, true},
		{"default-single-update", false, false},
		{"default-single-update-D3D11", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) { verifyPacedFrozenPixels(t, tc.preferD3D11, tc.preview) })
	}
}

func verifyPacedFrozenPixels(t *testing.T, preferD3D11, preview bool) {
	t.Chdir(t.TempDir())
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	uninit, err := media.OpenCOM()
	if err != nil {
		t.Fatal(err)
	}
	defer uninit()
	if err = media.StartFoundation(); err != nil {
		t.Fatal(err)
	}
	defer media.StopFoundation()
	const w, h, fps = 320, 192, 30
	enc, err := media.OpenEncoder(w, h, fps, 900)
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	dec, err := media.OpenDecoderPreferred(w, h, fps, preferD3D11)
	if err != nil {
		t.Fatal(err)
	}
	defer dec.Close()
	s := &session{enc: enc, nvencTried: true, needsIDR: true, desktop: &desktopMediaLink{ctx: t.Context(), peer: newStubLink()}}
	s.pacing.start(preview, false, false)
	pix := make([]byte, w*h*3/2)
	for i := range pix {
		if i < w*h {
			pix[i] = 40
		} else {
			pix[i] = 128
		}
	}
	fr := media.Frame{P: unsafe.Pointer(&pix[0]), Len: len(pix), NV12: true}
	if !enc.HardwareMFT() {
		s.pacing.choose(time.Now(), true, false, frameDamage{tiny: tinyFixture}, false, true, false)
		_, seq := s.encodeVideo(fr, true)
		if seq != 0 || s.pacing.tracking() || s.pacing.pending {
			t.Fatal("software MFT produced a preview receipt")
		}
		t.Log("HOST_PACING_SOFTWARE_BYPASS=PASS; hardware pixel path not exercised on this adapter")
		return
	}
	const x, y = 160, 96
	rect := [4]int32{x, y, x + 8, y + 6}
	decoded, offers := 0, 0
	bright := false
	submit := func() {
		offers++
		nal, seq := s.encodeVideo(fr, s.needsIDR)
		if len(nal) == 0 || (s.needsIDR && !proto.HasAnnexBIDR(nal)) {
			return
		}
		s.needsIDR = false
		if !s.sendFragments(nal) || !s.pacing.written(seq) {
			t.Fatal("missing attribution or local write")
		}
		dec.Feed(nal)
		recovery := dec.TakeRecoveryRequest()
		if err := dec.RecoveryError(); err != nil {
			t.Fatal(err)
		}
		if preferD3D11 && (recovery || dec.Path() == "system-memory") {
			t.Skip("preferred D3D11 not available for this stream; compatibility path tested independently")
		}
		for {
			p, dw, dh, n, ok := dec.NextRawSized()
			if !ok {
				break
			}
			if p == nil || dw != w || dh != h || n != len(pix) {
				t.Fatal("unexpected output geometry")
			}
			buf := unsafe.Slice((*byte)(p), n)
			sum := 0
			for dy := 1; dy < 5; dy++ {
				for dx := 1; dx < 7; dx++ {
					sum += int(buf[(y+dy)*w+x+dx])
				}
			}
			if buf[y*w+x-16] >= 80 || (bright && sum/24 <= 165) {
				t.Fatal("incorrect final picture")
			}
			bright = sum/24 > 165
			decoded++
			dec.Pop()
		}
	}
	now := time.Unix(1, 0)
	step := time.Second / fps
	for i := 0; i < 180; i++ {
		now = now.Add(step)
		if s.pacing.choose(now, true, false, frameDamage{tiny: rect}, false, s.needsIDR, false) == skipFrame {
			break
		}
		submit()
		time.Sleep(step)
		if !preview && decoded >= 4 {
			break
		}
	}
	if decoded < 4 || bright || preview && !s.pacing.verified {
		t.Fatal("missing decoded dark baseline")
	}
	drain := func() int {
		t.Helper()
		tail := 0
		for s.pacing.pending && tail < maxTailRetries {
			wait := time.Duration(s.pacing.captureWaitMS(false)) * time.Millisecond
			now = now.Add(wait)
			time.Sleep(wait)
			if s.pacing.choose(now, false, true, frameDamage{}, false, false, false) != replayFrame {
				t.Fatal("missed owed tail")
			}
			s.pacing.cached(now)
			submit()
			tail++
		}
		return tail
	}
	if !preview {
		// Let the old picture settle, then make exactly one change.
		drain()
		now = now.Add(time.Second)
		if bright || s.pacing.pending || s.pacing.choose(now, false, true, frameDamage{}, false, false, false) != skipFrame {
			t.Fatal("baseline did not settle")
		}
	}
	for dy := 0; dy < 6; dy++ {
		for dx := 0; dx < 8; dx++ {
			pix[(y+dy)*w+x+dx] = 210
		}
	}
	now = now.Add(step)
	choice := s.pacing.choose(now, true, false, frameDamage{tiny: rect}, !preview, false, false)
	if !preview {
		if choice != offerFrame {
			t.Fatal("single interactive update was not offered immediately")
		}
		submit()
	} else if choice != skipFrame {
		t.Fatal("fixture did not coalesce the final capture")
	}
	tail := drain()
	if s.pacing.pending || !bright || dec.ErrCount() != 0 || s.pacing.choose(now.Add(time.Minute), false, true, frameDamage{}, false, false, true) != skipFrame {
		t.Fatalf("final pixels: bright=%t pending=%t decoderErrors=%d tail=%d", bright, s.pacing.pending, dec.ErrCount(), tail)
	}
	if preferD3D11 && dec.Path() != "d3d11" {
		t.Fatalf("missing device-surface evidence: %s", dec.Path())
	}
	t.Logf("HOST_PACING_PIXELS=PASS hardwareMFT=%t rx=%s patch=8x6 tailOffers=%d offers=%d decoded=%d", enc.HardwareMFT(), dec.Path(), tail, offers, decoded)
}

func TestPreviewWatermarkRequiredForChangedPixels(t *testing.T) {
	a := media.FrameActivity{Known: true, NewContent: true, Width: 1920, Height: 1080, Bounds: [4]int32{0, 0, 64, 24}}
	for _, mode := range []string{"lan", "account", "legacy", "web", "watch"} {
		s := session{h: &Host{localAssistance: true}, limitedAssist: true, repair: &videoRepairSender{}}
		switch mode {
		case "account":
			s.desktop = &desktopMediaLink{}
		case "legacy":
			s.repair = nil
		case "watch":
			s.watchOnly = true
		case "web":
			s.h.webInvite = true
		}
		s.pacing.start(true, s.watchOnly, s.h.webInvite)
		s.pacing.useNVENC()
		d := s.pacingDamage(a)
		var omitted int
		at := time.Unix(1, 0)
		for i := 0; i < 90; i++ {
			if s.pacing.choose(at, true, false, d, false, i == 0, false) == skipFrame {
				omitted++
			} else {
				s.pacing.written(s.pacing.latest)
			}
			at = at.Add(time.Second / 30)
		}
		if (omitted > 0) != (mode == "lan") {
			t.Fatalf("%s: %d omitted", mode, omitted)
		}
		a.Identical = true
		if mode == "account" && !s.pacingDamage(a).identical {
			t.Fatal("lost exact-repeat evidence")
		}
		a.Identical = false
	}
}

func TestPreviewPacedNVENCFallbackRetainsDelayedMFTTail(t *testing.T) {
	for _, preferred := range []bool{true, false} {
		var s session
		p := &s.pacing
		p.start(preferred, false, false)
		now := time.Unix(1, 0)
		p.choose(now, true, false, frameDamage{}, false, true, false)
		p.useNVENC()
		p.written(p.latest)
		p.disable() // NVENC failed; exclude this stream from further coalescing
		s.encoderBoundary()
		p.cached(now)
		if !p.tailOnly || p.enabled || p.useLegacyMFT(true) {
			t.Fatal("no MF tail after fallback")
		}
		a := p.latest
		now = now.Add(16 * time.Millisecond)
		p.choose(now, true, false, frameDamage{}, false, true, false)
		b := p.latest
		if b == a || !p.written(a) || !p.pending || p.choose(now.Add(stillPoll), false, true, frameDamage{}, false, false, false) != replayFrame || !p.written(b) || p.pending {
			t.Fatal("hardware fallback lost a delayed final picture")
		}
		s.encoderBoundary()
		if !p.useLegacyMFT(false) || p.tracking() {
			t.Fatal("software fallback must use legacy cadence")
		}
	}
}
