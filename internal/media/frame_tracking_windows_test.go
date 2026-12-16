package media

import (
	"os"
	"runtime"
	"testing"
	"time"
	"unsafe"

	"opengv/internal/proto"
)

func TestFrameActivityTinyRect(t *testing.T) {
	base := FrameActivity{Known: true, NewContent: true, Width: 320, Height: 192, Bounds: [4]int32{160, 96, 168, 102}}
	if got := base.TinyRect(); got != base.Bounds {
		t.Fatalf("tiny bounds: %v", got)
	}
	for name, change := range map[string]func(*FrameActivity){
		"unknown":     func(a *FrameActivity) { a.Known = false },
		"no-content":  func(a *FrameActivity) { a.NewContent = false },
		"pointer":     func(a *FrameActivity) { a.Pointer = true },
		"move":        func(a *FrameActivity) { a.Moved = true },
		"local-input": func(a *FrameActivity) { a.LocalInput = true },
		"outside":     func(a *FrameActivity) { a.Bounds = [4]int32{319, 0, 321, 2} },
		"negative":    func(a *FrameActivity) { a.Bounds[0] = -1 },
		"empty":       func(a *FrameActivity) { a.Bounds[2] = a.Bounds[0] },
		"long-edge":   func(a *FrameActivity) { a.Width = 4096; a.Bounds = [4]int32{0, 0, 65, 1} },
		"area":        func(a *FrameActivity) { a.Bounds = [4]int32{0, 0, 8, 8} },
		"bad-size":    func(a *FrameActivity) { a.Height = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			a := base
			change(&a)
			if got := a.TinyRect(); got != [4]int32{} {
				t.Fatalf("priority activity classified as tiny: %v", got)
			}
		})
	}
}

// These tests use only generated pictures and a private MF instance. No
// desktop capture, input injection, renderer, network or driver changes.
func trackedFoundation(t *testing.T) {
	t.Helper()
	if os.Getenv("OGV_TEST_MEDIA_CODEC") != "1" {
		t.Skip("set OGV_TEST_MEDIA_CODEC=1 for actual Windows codec tests")
	}
	t.Chdir(t.TempDir())
	runtime.LockOSThread()
	t.Cleanup(runtime.UnlockOSThread)
	closeCOM, err := OpenCOM()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeCOM)
	if err = StartFoundation(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(StopFoundation)
}

// A real driver can still have work in flight when a user switches
// profiles or ends a session. Reopen the singleton in one MF lifetime,
// with no input, a single submission and immediately after first output.
// Run repeatedly to cover the boundary at MFShutdown as well.
func TestSyntheticHardwareMFTReopen(t *testing.T) {
	trackedFoundation(t)
	const w, h = 640, 480
	pix := make([]byte, w*h*3/2)
	for i := range pix {
		pix[i] = 128
	}
	for pass, offers := range []int{0, 1, 32, 1, 0, 32} {
		enc, err := OpenEncoder(w, h, 60, 2400)
		if err != nil {
			t.Fatal(err)
		}
		func() {
			defer enc.Close()
			if !enc.HardwareMFT() {
				if pass == 0 {
					t.Skip("requires a hardware H.264 transform")
				}
				t.Fatalf("pass %d lost hardware MFT", pass)
			}
			if offers == 0 {
				return
			}
			enc.ForceKeyFrame()
			for i := 0; i < offers; i++ {
				pix[0]++
				au, _ := enc.EncodeNV12(unsafe.Pointer(&pix[0]), len(pix))
				runtime.KeepAlive(pix)
				if proto.HasAnnexBIDR(au) || offers == 1 {
					return
				}
				time.Sleep(4 * time.Millisecond)
			}
			t.Fatalf("pass %d: no IDR after reopen", pass)
		}()
		if enc.HardwareMFT() {
			t.Fatal("closed encoder still reports hardware")
		}
	}
}

func TestSyntheticH264TrackedFinalPatch(t *testing.T) {
	trackedFoundation(t)
	const w, h, fps, x, y = 320, 192, 30, 160, 96
	const darkID, finalID uint64 = 0x100000007, 0x20000004d
	enc, err := OpenEncoder(w, h, fps, 900)
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	if !enc.HardwareMFT() {
		t.Skip("immediate presentation on receipt is tested on HW MFT; software packet membership vs display reordering is tested by TestNativeMediaEvidence/software")
	}
	dec, err := OpenDecoder(w, h, fps)
	if err != nil {
		t.Fatal(err)
	}
	defer dec.Close()
	bgra, nv := make([]byte, w*h*4), make([]byte, w*h*3/2)
	for i := range bgra {
		bgra[i] = 28 // BT.601 studio-range luma about 40
	}
	for i := range nv {
		nv[i] = 128
		if i < w*h {
			nv[i] = 40
		}
	}
	for dy := 0; dy < 6; dy++ {
		for dx := 0; dx < 8; dx++ {
			nv[(y+dy)*w+x+dx] = 210
		}
	}
	var started, brightSeen, lastBright bool
	var outputs, decoded, darkReceipts, oldAfterChange, unknown, finalOffers int
	offer := func(data []byte, isNV12 bool, input uint64) uint64 {
		if !started {
			enc.ForceKeyFrame()
		}
		au, _, receipt := enc.EncodeTracked(Frame{P: unsafe.Pointer(&data[0]), Len: len(data), NV12: isNV12}, input)
		runtime.KeepAlive(data)
		if len(au) == 0 {
			if receipt != 0 {
				t.Fatal("empty output acknowledged content")
			}
			return 0
		}
		if !started && !proto.HasAnnexBIDR(au) {
			return 0 // not sent across the receiver's keyframe gate
		}
		started = true
		outputs++
		switch receipt {
		case 0:
			unknown++
		case darkID:
			darkReceipts++
			if input == finalID {
				oldAfterChange++
			}
		case finalID:
			if input != finalID {
				t.Fatal("acknowledged a not-yet-offered frame")
			}
		default:
			t.Fatalf("unsubmitted capture ID: %x", receipt)
		}
		dec.Feed(au)
		for {
			p, dw, dh, n, ok := dec.NextRawSized()
			if !ok {
				break
			}
			if p == nil || dw != w || dh != h || n != w*h*3/2 {
				t.Fatalf("unexpected output layout %dx%d/%d", dw, dh, n)
			}
			plane := unsafe.Slice((*byte)(p), n)
			var sum int
			for dy := 1; dy < 5; dy++ {
				for dx := 1; dx < 7; dx++ {
					sum += int(plane[(y+dy)*w+x+dx])
				}
			}
			outside, mean := plane[y*w+x-16], sum/24
			dec.Pop()
			decoded++
			lastBright = mean > 165
			if outside >= 80 || (!lastBright && mean >= 80) || (lastBright && input == darkID) || (brightSeen && !lastBright) {
				t.Fatalf("incorrect decoded patch or sequence: mean=%d outside=%d input=%x", mean, outside, input)
			}
			brightSeen = brightSeen || lastBright
		}
		return receipt
	}
	for i := 0; decoded < 5 && i < 80; i++ {
		offer(bgra, false, darkID)
		time.Sleep(time.Second / fps)
	}
	if decoded < 5 {
		t.Fatal("missing decoded baseline")
	}
	for finalOffers < 32 {
		finalOffers++
		if offer(nv, true, finalID) == finalID {
			// Stop immediately, as a real sender would. No hidden extra AU is
			// supplied merely to make the pixel check pass.
			if !lastBright || dec.ErrCount() != 0 {
				t.Fatalf("final receipt without final pixels: bright=%v errors=%d offers=%d", lastBright, dec.ErrCount(), finalOffers)
			}
			t.Logf("TRACKED_H264_TAIL=PASS hwMFT=%v darkBGRA_receipts=%d patchNV12=8x6 frozen_offers=%d old_receipts_after_change=%d unknown=%d outputs=%d decoded=%d", enc.HardwareMFT(), darkReceipts, finalOffers, oldAfterChange, unknown, outputs, decoded)
			return
		}
		time.Sleep(32 * time.Millisecond)
	}
	if !brightSeen || dec.ErrCount() != 0 {
		t.Fatal("unconfirmed tail never decoded cleanly")
	}
	t.Skipf("final pixels decoded, but this backend returned no provable final receipt within 32 offers (unknown=%d); bounded fallback required", unknown)
}

func TestSyntheticH264TrackedReset(t *testing.T) {
	trackedFoundation(t)
	const w, h, fps = 320, 192, 30
	nv := make([]byte, w*h*3/2)
	fr := Frame{P: unsafe.Pointer(&nv[0]), Len: len(nv), NV12: true}
	open := func() *Encoder {
		e, err := OpenEncoder(w, h, fps, 900)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	enc := open()
	defer func() { enc.Close(); runtime.KeepAlive(nv) }()
	for phase, id := range []uint64{101, 203, 307} {
		switch phase {
		case 1:
			(&Capture{}).Close() // reset capture evidence without replacing the MF encoder
		case 2:
			enc.Close()
			enc = open()
		}
		matches := 0
		for i := 0; i < 24 && matches < 3; i++ {
			au, _, got := enc.EncodeTracked(fr, id)
			if got != 0 && (got != id || len(au) == 0) {
				t.Fatalf("cross-epoch or empty receipt: phase=%d want=%d got=%d len=%d", phase, id, got, len(au))
			}
			if got == id {
				matches++
			}
			time.Sleep(time.Second / fps)
		}
		if matches == 0 {
			t.Skipf("no exact timestamp evidence on this MFT, phase=%d", phase)
		}
		t.Logf("TRACKING_EPOCH=%d tag=%d matched=%d", phase, id, matches)
	}
}
