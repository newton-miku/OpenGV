package proto

import (
	"bytes"
	"testing"
)

func TestStreamSizeWire(t *testing.T) {
	// Android and older desktop peers still send the original 8-byte request.
	r := DisplaySwitchRequest{ID: 0x12345678, Index: 2, Tier: 1080}
	legacy := []byte{0x78, 0x56, 0x34, 0x12, 2, 0, 0, 0}
	wire := append(bytes.Clone(legacy), 0x38, 4, 0, 0)
	if CtrlStreamSize != 66 || !bytes.Equal(r.Marshal(), legacy) || !bytes.Equal(r.MarshalStreamSize(), wire) {
		t.Fatalf("wire changed: display=%x resize=%x", r.Marshal(), r.MarshalStreamSize())
	}
	if got, err := ParseDisplaySwitchRequest(legacy); err != nil || got != (DisplaySwitchRequest{ID: r.ID, Index: 2}) {
		t.Fatalf("legacy switch acquired a tier: %+v, %v", got, err)
	}
	if _, err := ParseDisplaySwitchRequest(wire); err == nil {
		t.Fatal("resize accepted as a display switch")
	}
	for _, tier := range []uint32{StreamNative, 720, 1080, 1440, 2160} {
		r.Tier = tier
		if got, err := ParseStreamSizeRequest(r.MarshalStreamSize()); err != nil || got != r {
			t.Fatalf("tier %d: %+v, %v", tier, got, err)
		}
	}
	for _, b := range [][]byte{nil, legacy, wire[:11], append(bytes.Clone(wire), 0), (DisplaySwitchRequest{Tier: 720}).MarshalStreamSize()} {
		if _, err := ParseStreamSizeRequest(b); err == nil {
			t.Errorf("accepted invalid request %x", b)
		}
	}
	for _, tier := range []uint32{0, 2, 480, 719, 1280, 2161, ^uint32(0)} {
		r.Tier = tier
		if _, err := ParseStreamSizeRequest(r.MarshalStreamSize()); err == nil {
			t.Errorf("accepted invalid tier %d", tier)
		}
		if w, h := FitStream(3840, 2160, tier); w != 0 || h != 0 {
			t.Errorf("invalid tier %d fit to %dx%d", tier, w, h)
		}
	}
}

func TestFitStream(t *testing.T) {
	for _, tc := range []struct {
		w, h   int
		tier   uint32
		dw, dh int
	}{
		{3840, 2160, 720, 1280, 720},
		{3840, 2160, 1080, 1920, 1080},
		{3840, 2160, 1440, 2560, 1440},
		{7680, 4320, 2160, 3840, 2160},
		{8192, 4320, StreamNative, 8192, 4320},
		{3440, 1440, 1080, 1920, 802},
		{5120, 1440, 720, 1280, 360},
		{2880, 1800, 1080, 1728, 1080},
		{2048, 1536, 720, 960, 720},
		{2256, 1504, 1440, 2160, 1440},
		{2000, 2000, 1080, 1080, 1080},
		{1366, 768, 720, 1280, 718},
		{1024, 768, 1080, 1024, 768},
		{2, 2, 2160, 2, 2},
		{8192, 2, 1080, 0, 0},
		{8192, 4322, 720, 0, 0},
		{8194, 222, 720, 0, 0},
		{1919, 1080, 720, 0, 0},
		{1920, 1079, StreamNative, 0, 0},
		{0, 1080, 1080, 0, 0},
		{-2, 1080, StreamNative, 0, 0},
	} {
		// The same fit, transposed, must work in portrait as well. The
		// unfixed edge may lose less than two pixels, never round up.
		for range 2 {
			w, h := FitStream(tc.w, tc.h, tc.tier)
			if w != tc.dw || h != tc.dh {
				t.Errorf("%dx%d tier %d: got %dx%d, want %dx%d", tc.w, tc.h, tc.tier, w, h, tc.dw, tc.dh)
			}
			if w != 0 && (!ValidNV12Dimensions(uint32(w), uint32(h)) || w > tc.w || h > tc.h ||
				(w*tc.h/tc.w)&^1 != h && (h*tc.w/tc.h)&^1 != w) {
				t.Errorf("not a native-compatible downscale: %dx%d -> %dx%d", tc.w, tc.h, w, h)
			}
			tc.w, tc.h, tc.dw, tc.dh = tc.h, tc.w, tc.dh, tc.dw
		}
	}
}
