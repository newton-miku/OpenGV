package main

import (
	"os"
	"runtime"
	"testing"
	"time"
	"unsafe"

	"opengv/internal/media"
	"opengv/internal/proto"
)

const cadenceFixtureW, cadenceFixtureH = 320, 192

type cadenceFixtureEpoch struct {
	fps int
	y   byte
	aus [][]byte
}

// Generate the encoded epochs first so their encoder scheduling is outside the
// decoder throughput measurements. No capture texture, renderer or user prefs.
func buildCadenceFixtureEpoch(t *testing.T, fps int, y byte) cadenceFixtureEpoch {
	t.Helper()
	const w, h = cadenceFixtureW, cadenceFixtureH
	enc, err := media.OpenEncoder(w, h, fps, 1400)
	if err != nil {
		t.Fatalf("open %d FPS synthetic encoder: %v", fps, err)
	}
	defer enc.Close()
	nv := make([]byte, w*h*3/2)
	for i := range nv[:w*h] {
		nv[i] = y
	}
	for i := w * h; i < len(nv); i++ {
		nv[i] = 128
	}
	phase := cadenceFixtureEpoch{fps: fps, y: y}
	for i := 0; i < 256 && len(phase.aus) < 40; i++ {
		if i%8 == 0 || len(phase.aus) == 0 {
			enc.ForceKeyFrame()
		}
		// Small changing corner; the centre pixel still identifies the epoch.
		for j := 0; j < w*8; j++ {
			nv[j] = 32 + byte(i%177)
		}
		au, _ := enc.EncodeNV12(unsafe.Pointer(&nv[0]), len(nv))
		if len(au) != 0 && (len(phase.aus) != 0 || proto.HasAnnexBIDR(au)) {
			phase.aus = append(phase.aus, au)
		} else {
			time.Sleep(time.Millisecond) // bounded wait for an asynchronous source MFT
		}
	}
	if len(phase.aus) != 40 {
		t.Fatalf("%d FPS source: only %d AU batches after IDR", fps, len(phase.aus))
	}
	return phase
}

// One decoder configured at 30 FPS sees correctly ordered H.264/IDR epochs
// at 30, 60, 90, 144 and finally 30 again. Deliberately do not sleep between
// inputs, reconstruct the decoder or turn a local throughput figure into a
// promised desktop FPS. Device preference may legitimately select fallback.
func TestLiveSwitchedCadenceOnFixedDecoder(t *testing.T) {
	if os.Getenv("OGV_TEST_MEDIA_CODEC") != "1" {
		t.Skip("set OGV_TEST_MEDIA_CODEC=1 for capture-free Windows MFT evidence")
	}
	t.Chdir(t.TempDir()) // isolate native codec logs
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	uninit, err := media.OpenCOM()
	if err != nil {
		t.Fatal(err)
	}
	defer uninit()
	if err := media.StartFoundation(); err != nil {
		t.Fatal(err)
	}
	defer media.StopFoundation()
	var epochs []cadenceFixtureEpoch
	for i, fps := range []int{30, 60, 90, 144, 30} {
		epochs = append(epochs, buildCadenceFixtureEpoch(t, fps, byte(40+42*i)))
	}
	for _, prefer := range []bool{false, true} {
		checkCadenceFixtureDecoder(t, epochs, prefer)
	}
}

func checkCadenceFixtureDecoder(t *testing.T, epochs []cadenceFixtureEpoch, prefer bool) {
	t.Helper()
	const w, h = cadenceFixtureW, cadenceFixtureH
	dec, err := media.OpenDecoderPreferred(w, h, 30, prefer)
	if err != nil {
		t.Fatal(err)
	}
	defer dec.Close()
	var recoveries int
	waitIDR := true
	for _, p := range epochs {
		started := time.Now()
		var frames, fresh int
		for _, au := range p.aus {
			if waitIDR && !proto.HasAnnexBIDR(au) {
				continue
			}
			waitIDR = false
			dec.Feed(au)
			if dec.TakeRecoveryRequest() {
				recoveries++
				waitIDR = true
			}
			if err := dec.RecoveryError(); err != nil {
				t.Fatal(err)
			}
			for {
				ptr, dw, dh, n, ok := dec.NextRawSized()
				if !ok {
					break
				}
				if ptr == nil || dw != w || dh != h || n != w*h*3/2 {
					t.Fatalf("%d FPS unexpected NV12 %dx%d/%d", p.fps, dw, dh, n)
				}
				y := int(unsafe.Slice((*byte)(ptr), n)[w*h/2+w/2])
				dec.Pop()
				frames++
				if absY := y - int(p.y); absY >= -9 && absY <= 9 {
					fresh++
				} else if fresh != 0 {
					t.Fatalf("%d FPS regressed to a prior epoch after fresh pictures: y=%d want=%d", p.fps, y, p.y)
				}
			}
		}
		elapsed := time.Since(started)
		if fresh < 8 || recoveries > 1 || dec.ErrCount() > uint32(recoveries) {
			t.Fatalf("%d FPS stale/failed decoder: prefer_device=%t path=%s fresh=%d frames=%d recovery=%d errors=%d", p.fps, prefer, dec.Path(), fresh, frames, recoveries, dec.ErrCount())
		}
		t.Logf("initial=30 source=%d prefer_device=%t path=%s generated_batches=%d decoded=%d fresh=%d recovery=%d elapsed=%v decode_fps=%.1f", p.fps, prefer, dec.Path(), len(p.aus), frames, fresh, recoveries, elapsed, float64(frames)/elapsed.Seconds())
	}
}
