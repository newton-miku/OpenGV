//go:build windows && cgo

package hostedinvite

import (
	"encoding/binary"
	"encoding/hex"
	"os"
	"runtime"
	"testing"
	"time"
	"unsafe"

	"opengv/internal/media"
	"opengv/internal/proto"
	"opengv/internal/webnative"
)

// realEncoderSets copies the actual parameter sets; it does not manufacture
// SPS bytes or rewrite the level to match the decoder. Some Windows MFTs
// send Annex B in band, others also supply an AVCDecoderConfigurationRecord.
func realEncoderSets(b []byte) []byte {
	if len(b) == 0 || len(b) > 64<<10 {
		return nil
	}
	if b[0] != 1 {
		return b
	}
	if len(b) < 7 {
		return nil
	}
	ns := int(b[5] & 31)
	b = b[6:]
	var out []byte
	for section := 0; section < 2; section++ {
		n := ns
		want := byte(7)
		if section == 1 {
			if len(b) < 1 {
				return nil
			}
			n, b, want = int(b[0]), b[1:], 8
		}
		if n == 0 {
			return nil
		}
		for j := 0; j < n; j++ {
			if len(b) < 2 {
				return nil
			}
			l := int(binary.BigEndian.Uint16(b))
			b = b[2:]
			if l == 0 || l > len(b) || b[0]&31 != want {
				return nil
			}
			out = append(out, 0, 0, 0, 1)
			out = append(out, b[:l]...)
			b = b[l:]
		}
	}
	return out
}

// This test never opens a display, browser, socket, microphone or OS input API.
func TestWebInviteSyntheticWindowsSPS(t *testing.T) {
	if os.Getenv("OGV_TEST_WEBINVITE_SPS") != "1" {
		t.Skip("opt-in synthetic Windows Media Foundation encode")
	}
	t.Chdir(t.TempDir())
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	end, err := media.OpenCOM()
	if err != nil {
		t.Fatal(err)
	}
	defer end()
	if err := media.StartFoundation(); err != nil {
		t.Fatal(err)
	}
	defer media.StopFoundation()
	const w, h, fps, kbps = 1280, 720, 30, 4000
	e, err := media.OpenEncoder(w, h, fps, kbps)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	nv := make([]byte, w*h*3/2)
	for i := w * h; i < len(nv); i++ {
		nv[i] = 128
	}
	for i := range 90 {
		for j := range w * h {
			nv[j] = byte(36 + ((j/w)/64+i/10)%2*150)
		}
		if i%10 == 0 {
			e.ForceKeyFrame()
		}
		au, _ := e.EncodeNV12(unsafe.Pointer(&nv[0]), len(nv))
		runtime.KeepAlive(nv)
		if proto.HasAnnexBIDR(au) {
			p, ok := keyProfile(au)
			if !ok {
				if sets := realEncoderSets(e.AVCC()); len(sets) > 0 {
					p, ok = keyProfile(append(append([]byte{}, sets...), au...))
				}
			}
			if !ok {
				t.Fatal("actual IDR did not provide usable source SPS/PPS")
			}
			selected, err := parseOffer(chromeShape(), p, webnative.Info{Width: w, Height: h, FPS: fps})
			if err != nil {
				t.Fatalf("actual H264 SPS=%s class=%s did not fit the observed Chrome158 offer", hex.EncodeToString(p[:]), p.class())
			}
			t.Logf("synthetic=%dx%d@%d requested_kbps=%d MF_hardware=%t source_sps=%s class=%s selected_fmtp=%s", w, h, fps, kbps, e.HardwareMFT(), hex.EncodeToString(p[:]), p.class(), selected.SDPFmtpLine)
			return
		}
		time.Sleep(time.Second / fps)
	}
	t.Fatal("no IDR in 90 synthetic offers")
}
