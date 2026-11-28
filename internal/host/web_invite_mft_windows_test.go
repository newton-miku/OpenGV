//go:build windows && cgo

package host

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"runtime"
	"testing"
	"time"
	"unsafe"

	"github.com/pion/webrtc/v4/pkg/media/h264reader"

	"opengv/internal/media"
	"opengv/internal/proto"
)

// No host listener, capture, input, window, audio, or display-mode APIs. Drive
// the production invite scaler and MFT with four generated quadrant markers.
func TestWebInviteGeneratedMFT(t *testing.T) {
	if os.Getenv("OGV_TEST_WEBINVITE_SPS") != "1" {
		t.Skip("set OGV_TEST_WEBINVITE_SPS=1 on Windows with Media Foundation")
	}
	t.Chdir(t.TempDir())
	for _, tc := range []struct {
		name             string
		w, h, outW, outH int
		rotation         uint32
		nv12             bool
		tier             proto.InviteVideoTier
	}{
		{"compat-1080p-BGRA", 1920, 1080, 1280, 720, 0, false, proto.Invite720p30},
		{"high-1080p-BGRA", 1920, 1080, 1920, 1080, 0, false, proto.Invite1080p60},
		{"high-4K-NV12", 3840, 2160, 1920, 1080, 0, true, proto.Invite1080p60},
		{"high-portrait-BGRA", 1920, 1080, 606, 1080, 90, false, proto.Invite1080p60},
		{"compat-1080p-NV12", 1920, 1080, 1280, 720, 0, true, proto.Invite720p30},
		{"compat-4K-NV12", 3840, 2160, 1280, 720, 0, true, proto.Invite720p30},
		{"compat-portrait-DXGI90-BGRA", 1920, 1080, 404, 720, 90, false, proto.Invite720p30},
	} {
		t.Run(tc.name, func(t *testing.T) {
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
			d := media.Display{Width: uint32(tc.w), Height: uint32(tc.h), Rotation: tc.rotation}
			if tc.rotation == 90 {
				d.Width, d.Height = d.Height, d.Width
			}
			f, err := fitWebInviteFrames(tc.w, tc.h, d, tc.tier)
			if err != nil || f.width != tc.outW || f.height != tc.outH {
				t.Fatalf("encoder layout, want %dx%d: %v", tc.outW, tc.outH, err)
			}
			s := &session{h: &Host{webInvite: true}, inviteFrames: f, inviteTier: tc.tier}
			setting := tc.tier.Settings()
			s.publishProfile(videoProfile{int32(setting.FPS), int32(setting.Kbps)})
			s.h.maxBitrate.Store(int32(setting.Kbps))
			if err := s.openProfileEncoder(f.width, f.height, media.OpenEncoder); err != nil {
				t.Fatal(err)
			}
			defer s.closePipeline()
			dec, err := media.OpenDecoder(s.capW, s.capH, setting.FPS)
			if err != nil {
				t.Fatal(err)
			}
			defer dec.Close()
			src, want := generatedInviteQuads(tc.w, tc.h, tc.nv12)
			if tc.rotation == 90 {
				want = [4]byte{want[2], want[0], want[3], want[1]}
			}
			fr := media.Frame{P: unsafe.Pointer(unsafe.SliceData(src)), Len: len(src), NV12: tc.nv12}
			var sps [3]byte
			idr, sent := false, 0
			for range 90 {
				au, _ := s.encodeVideo(fr, !idr)
				if s.nvencTried || s.nvenc {
					t.Fatal("invitation attempted to encode the unscaled capture texture")
				}
				if !idr && proto.HasAnnexBIDR(au) {
					maxLevel := byte(31)
					if tc.tier == proto.Invite1080p60 {
						maxLevel = 42
					}
					sps = inviteIDRProfile(t, au, maxLevel)
					idr = true
				}
				if idr && len(au) != 0 {
					sent++
					dec.Feed(au)
				}
				if p, w, h, n, ok := dec.NextRawSized(); ok {
					if p == nil || w != tc.outW || h != tc.outH || n != w*h*3/2 {
						t.Fatalf("decoded layout %dx%d/%d, want %dx%d/tight NV12", w, h, n, tc.outW, tc.outH)
					}
					y := unsafe.Slice((*byte)(p), w*h)
					for i, v := range want {
						actual := int(y[(h/4+(i/2)*(h/2))*w+w/4+(i%2)*(w/2)])
						if actual < int(v)-10 || actual > int(v)+10 {
							t.Fatalf("decoded quadrant %d luma %d, want %d ± 10", i, actual, v)
						}
					}
					dec.Pop()
					t.Logf("source=%dx%d rotation=%d tightNV12=%t fitted=%dx%d@%d/%dkbps MFhardware=%t realSPS=%x PPS+IDR=true decoded_quadrants=4 encoded=%d", tc.w, tc.h, tc.rotation, tc.nv12, w, h, setting.FPS, setting.Kbps, s.enc.HardwareMFT(), sps, sent)
					return
				}
				time.Sleep(time.Second / time.Duration(setting.FPS))
			}
			t.Fatalf("no decoded picture: idr=%t encoded=%d decoderErrors=%d", idr, sent, dec.ErrCount())
		})
	}
}

// An unopened singleton has no duplication object: the native capture ABI
// immediately returns Lost, without calling AcquireNextFrame. The intentionally
// empty device name would also reject a mistaken retry before any display open.
func TestWebInviteCaptureLostClosesInputAndTransport(t *testing.T) {
	if os.Getenv("OGV_TEST_WEBINVITE_SPS") != "1" {
		t.Skip("set OGV_TEST_WEBINVITE_SPS=1 for the unopened Windows capture fixture")
	}
	t.Chdir(t.TempDir())
	s, effects := newShutdownSession(false) // key, button, rect and clip are spies
	peer, local := net.Pipe()
	defer peer.Close()
	defer local.Close()
	s.c, s.h = local, &Host{webInvite: true}
	s.cap, s.enc = &media.Capture{}, &media.Encoder{} // neither native resource is opened
	s.publishProfile(videoProfile{webInviteFPS, webInviteKbps})
	s.h.maxBitrate.Store(webInviteKbps)
	pressShutdownInputs(s)
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.runVideoLoop(noProfileRestart, noProfileRestart)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		s.stop.Store(true) // terminate any mistaken native retry; never open a display
		<-done
		t.Fatal("web invite did not close promptly on lost capture")
	}
	pressShutdownInputs(s) // no late input may reach the old display
	blockShutdownInput(t, effects, []string{"key 13 28 true true", "button 1 true", "key 13 28 false true", "button 1 false"})
	_ = peer.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := peer.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("lost capture left peer control open: %v", err)
	}
}

func inviteIDRProfile(t *testing.T, au []byte, maxLevel byte) [3]byte {
	t.Helper()
	r, err := h264reader.NewReader(bytes.NewReader(au))
	if err != nil {
		t.Fatal(err)
	}
	var p [3]byte
	var pps bool
	for {
		n, err := r.NextNAL()
		if err != nil {
			t.Fatalf("real Annex B IDR with SPS/PPS not found: %v", err)
		}
		switch n.UnitType {
		case 7:
			if len(n.Data) < 4 {
				t.Fatal("truncated real SPS")
			}
			p = [3]byte(n.Data[1:4])
		case 8:
			pps = len(n.Data) >= 2
		case 1, 2, 3, 4, 5:
			if n.UnitType != 5 || !pps || p[0] != 0x4d || p[1]&0xaf != 0 || p[2] == 0 || p[2] > maxLevel {
				t.Fatalf("first VCL=%d SPS=%x PPS=%t, want real Main ≤ level_idc %d followed by IDR", n.UnitType, p, pps, maxLevel)
			}
			return p
		}
	}
}

func generatedInviteQuads(w, h int, nv12 bool) ([]byte, [4]byte) {
	shade := [4]byte{32, 92, 164, 232}
	var luma [4]byte
	for i, v := range shade {
		luma[i] = byte(((220*int(v) + 128) >> 8) + 16)
	}
	n := w * h * 4
	if nv12 {
		n = w * h * 3 / 2
	}
	b := make([]byte, n)
	for y := range h {
		for x := range w {
			i := y*w + x
			q := (y/(h/2))*2 + x/(w/2)
			if nv12 {
				b[i] = luma[q]
			} else {
				b[i*4], b[i*4+1], b[i*4+2], b[i*4+3] = shade[q], shade[q], shade[q], 255
			}
		}
	}
	if nv12 {
		for i := w * h; i < len(b); i++ {
			b[i] = 128
		}
	}
	return b, luma
}
