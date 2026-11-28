package media

import (
	"os"
	"runtime"
	"testing"
	"time"
	"unsafe"

	"opengv/internal/proto"
)

// The screen stops changing immediately after one 8x6 patch turns bright.
// Only the frozen latest buffer may be retried: seeing an AU is not proof the
// patch reached the decoder. No desktop, network, or driver changes are used.
func TestSyntheticH264FinalTinyUpdate(t *testing.T) {
	if os.Getenv("OGV_TEST_MEDIA_CODEC") != "1" {
		t.Skip("set OGV_TEST_MEDIA_CODEC=1 on Windows with Media Foundation")
	}
	t.Chdir(t.TempDir())
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	closeCOM, err := OpenCOM()
	if err != nil {
		t.Fatal(err)
	}
	defer closeCOM()
	if err := StartFoundation(); err != nil {
		t.Fatal(err)
	}
	defer StopFoundation()
	const w, h, fps = 320, 192, 30
	enc, err := OpenEncoder(w, h, fps, 900)
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	dec, err := OpenDecoder(w, h, fps)
	if err != nil {
		t.Fatal(err)
	}
	defer dec.Close()
	pix := make([]byte, w*h*3/2)
	for i := range pix {
		if i < w*h {
			pix[i] = 40
		} else {
			pix[i] = 128
		}
	}
	const x0, y0 = 160, 96
	var started, baseline, final bool
	var outputs, decoded, staleAfterChange int
	submit := func(changed bool) {
		if !started {
			enc.ForceKeyFrame()
		}
		au, _ := enc.EncodeNV12(unsafe.Pointer(&pix[0]), len(pix))
		if len(au) > 0 && (started || proto.HasAnnexBIDR(au)) {
			started = true
			outputs++
			dec.Feed(au)
		}
		for {
			p, dw, dh, n, ok := dec.NextRawSized()
			if !ok {
				break
			}
			if p == nil || dw != w || dh != h || n != w*h*3/2 {
				t.Fatalf("unexpected decoded layout %dx%d/%d", dw, dh, n)
			}
			y := unsafe.Slice((*byte)(p), n)
			var sum int
			for dy := 1; dy < 5; dy++ {
				for dx := 1; dx < 7; dx++ {
					sum += int(y[(y0+dy)*w+x0+dx])
				}
			}
			mean, surround := sum/24, y[y0*w+x0-16]
			dec.Pop()
			decoded++
			if surround >= 80 {
				t.Fatalf("outside the patch changed: luma=%d", surround)
			}
			if !changed {
				if mean >= 80 {
					t.Fatalf("invalid dark baseline: luma=%d", mean)
				}
				baseline = true
			} else if mean > 165 {
				final = true
			} else if final {
				t.Fatalf("old picture presented after final update: luma=%d", mean)
			} else {
				staleAfterChange++
			}
		}
	}
	for i := 0; i < 120 && (!baseline || decoded < 4); i++ {
		submit(false)
		time.Sleep(time.Second / fps)
	}
	if !baseline || decoded < 4 {
		t.Fatal("missing IDR or decoded dark baseline")
	}
	for dy := 0; dy < 6; dy++ {
		for dx := 0; dx < 8; dx++ {
			pix[(y0+dy)*w+x0+dx] = 210
		}
	}
	var offers int
	for offers < 32 && !final {
		offers++
		submit(true)
		if !final {
			time.Sleep(32 * time.Millisecond)
		}
	}
	if !final || dec.ErrCount() != 0 {
		t.Fatalf("final patch not decoded cleanly: offers=%d final=%t errors=%d", offers, final, dec.ErrCount())
	}
	t.Logf("H264_TINY_TAIL=PASS hwMFT=%t patch=8x6 frozen_offers=%d stale_decoded_after_change=%d outputs=%d decoded=%d", enc.HardwareMFT(), offers, staleAfterChange, outputs, decoded)
}
