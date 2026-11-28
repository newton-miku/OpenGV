package media

import (
	"os"
	"runtime"
	"testing"
	"time"
	"unsafe"

	"opengv/internal/proto"
)

// Opt-in: exercise the real Windows MFTs using only generated pixels. No capture,
// window, network, or device changes; isolate the native diagnostic logs.
func TestSyntheticH264RoundTrip(t *testing.T) { syntheticRoundTrip(t, false) }

func TestSyntheticH264PreferredRoundTrip(t *testing.T) { syntheticRoundTrip(t, true) }

func syntheticRoundTrip(t *testing.T, preferDevice bool) {
	t.Helper()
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
	var dec *Decoder
	if preferDevice {
		dec, err = OpenDecoderPreferred(w, h, fps, true)
	} else {
		dec, err = OpenDecoder(w, h, fps)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer dec.Close()
	initial := dec.Path()
	if (initial != "system-memory" && (!preferDevice || initial != "pending")) || dec.TakeRecoveryRequest() || dec.RecoveryError() != nil {
		t.Fatalf("unexpected open path=%s preference=%v recovery=%v", initial, preferDevice, dec.RecoveryError())
	}
	nv := make([]byte, w*h*3/2)
	for i := w * h; i < len(nv); i++ {
		nv[i] = 128
	}
	var sent, pictures int
	var idr, dark, light bool
	waitIDR, requests := true, 0
	for i := 0; i < 150; i++ {
		luma := byte(40)
		if i%40 >= 20 {
			luma = 205
		}
		for j := 0; j < w*h; j++ {
			nv[j] = luma
		}
		if waitIDR || i%30 == 0 {
			enc.ForceKeyFrame()
		}
		au, _ := enc.EncodeNV12(unsafe.Pointer(&nv[0]), len(nv))
		if len(au) > 0 {
			if proto.HasAnnexBIDR(au) {
				idr, waitIDR = true, false
			}
			if !waitIDR {
				sent++
				dec.Feed(au)
			}
		}
		if dec.TakeRecoveryRequest() {
			requests++
			if !preferDevice || requests != 1 || dec.Path() != "system-memory" || dec.TakeRecoveryRequest() {
				t.Fatalf("invalid recovery transition: path=%s requests=%d", dec.Path(), requests)
			}
			if _, _, _, _, ok := dec.NextRawSized(); ok {
				t.Fatal("prior transform left a stale picture")
			}
			waitIDR, dark, light, pictures = true, false, false, 0
		}
		if err := dec.RecoveryError(); err != nil {
			t.Fatal(err)
		}
		for {
			p, dw, dh, n, ok := dec.NextRawSized()
			if !ok {
				break
			}
			if p == nil || dw != w || dh != h || n != w*h*3/2 {
				t.Fatalf("unexpected decoded layout %dx%d/%d", dw, dh, n)
			}
			if path := dec.Path(); path != "system-memory" && (!preferDevice || path != "d3d11") {
				t.Fatalf("decoder produced data on unproven path %s", path)
			}
			y := unsafe.Slice((*byte)(p), n)[w*h/2+w/2]
			dark, light = dark || y < 80, light || y > 165
			pictures++
			dec.Pop()
		}
		if dark && light && pictures >= 3 {
			break
		}
		time.Sleep(time.Second / fps)
	}
	if !idr || !dark || !light || pictures < 3 || (!preferDevice && dec.ErrCount() != 0) || dec.ErrCount() < uint32(requests) || dec.ErrCount() > 1 {
		t.Fatalf("idr=%v sent=%d decoded=%d dark=%v light=%v errors=%d", idr, sent, pictures, dark, light, dec.ErrCount())
	}
	t.Logf("H264_ROUNDTRIP=PASS hwMFT=%t preferD3D11=%t decoder=MS-H264-%s initial=%s dimensions=%dx%d idr=%t encoded=%d decoded=%d both_luma_levels=true recovery_requests=%d", enc.HardwareMFT(), preferDevice, dec.Path(), initial, w, h, idr, sent, pictures, requests)
}
