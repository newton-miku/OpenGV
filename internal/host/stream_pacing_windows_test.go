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
	}{{"compatibility", false}, {"prefer-D3D11", true}} {
		t.Run(tc.name, func(t *testing.T) { verifyPacedFrozenPixels(t, tc.preferD3D11) })
	}
}

func verifyPacedFrozenPixels(t *testing.T, preferD3D11 bool) {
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
	s := &session{enc: enc, nvencTried: true, needsIDR: true, pacing: streamPacing{enabled: true}, desktop: &desktopMediaLink{ctx: t.Context(), peer: newStubLink()}}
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
		s.pacing.choose(time.Now(), true, false, tinyFixture, false, true, false)
		_, seq := s.encodeVideo(fr, true)
		if seq != 0 || s.pacing.enabled || s.pacing.pending {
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
	for i := 0; i < 180; i++ {
		now = now.Add(16 * time.Millisecond)
		if s.pacing.choose(now, true, false, rect, false, s.needsIDR, false) == skipFrame {
			break
		}
		submit()
		time.Sleep(6 * time.Millisecond)
	}
	if decoded < 4 || bright || !s.pacing.verified {
		t.Fatal("missing decoded dark baseline")
	}
	for dy := 0; dy < 6; dy++ {
		for dx := 0; dx < 8; dx++ {
			pix[(y+dy)*w+x+dx] = 210
		}
	}
	now = now.Add(16 * time.Millisecond)
	if s.pacing.choose(now, true, false, rect, false, false, false) != skipFrame {
		t.Fatal("fixture did not coalesce the final capture")
	}
	tail := 0
	for s.pacing.pending && tail < maxTailRetries {
		now = now.Add(stillPoll)
		if s.pacing.choose(now, false, true, [4]int32{}, false, false, false) != replayFrame {
			t.Fatal("missed owed tail")
		}
		submit()
		tail++
		time.Sleep(stillPoll)
	}
	if s.pacing.pending || !bright || dec.ErrCount() != 0 || s.pacing.choose(now.Add(time.Minute), false, true, [4]int32{}, false, false, true) != skipFrame {
		t.Fatalf("final pixels: bright=%t pending=%t decoderErrors=%d tail=%d", bright, s.pacing.pending, dec.ErrCount(), tail)
	}
	if preferD3D11 && dec.Path() != "d3d11" {
		t.Fatalf("missing device-surface evidence: %s", dec.Path())
	}
	t.Logf("HOST_PACING_PIXELS=PASS hardwareMFT=%t rx=%s patch=8x6 tailOffers=%d offers=%d decoded=%d", enc.HardwareMFT(), dec.Path(), tail, offers, decoded)
}
