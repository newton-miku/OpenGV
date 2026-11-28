//go:build windows && cgo

package hostedinvite

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
	"unsafe"

	"opengv/internal/media"
	"opengv/internal/proto"
	"opengv/internal/webnative"
)

type qaVideoOnly struct {
	*memoryMedia
	info webnative.Info
}

func (m *qaVideoOnly) Info() webnative.Info { return m.info }

// This isolated codec fixture never calls capture, input, native admission or
// a broker. AuthWait/denial/revocation are exercised in the separate hosted
// viewer suite. Generate real MF access units, negotiate the actual peer and
// sample a Chromium video element and RTCInboundRtpStreamStats on loopback.
func TestBrowserDecodesMeasuredWebInviteVideo(t *testing.T) {
	if os.Getenv("OGV_TEST_INVITE_RTC") != "1" {
		t.Skip("set OGV_TEST_INVITE_RTC=1 for Windows MF + private local Chromium")
	}
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	asset, err := os.ReadFile(filepath.Join(root, "web", "hosted-invite", "video-quality.mjs"))
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir()) // isolate encoder diagnostics from repository files
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, "<!doctype html><title>Private codec fixture</title>")
		case "/video-quality.mjs":
			w.Header().Set("Content-Type", "text/javascript")
			w.Write(asset)
		default:
			http.NotFound(w, r)
		}
	}))
	defer site.Close()
	for _, mode := range []string{"compat", "probe"} {
		t.Run(mode, func(t *testing.T) {
			ctx, expire := context.WithTimeout(context.Background(), 25*time.Second)
			defer expire()
			cmd := exec.CommandContext(ctx, "node", filepath.Join(root, "tools", "hosted-invite-qa", "quality-receiver.mjs"), mode, site.URL)
			reader, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			writer, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err = cmd.Start(); err != nil {
				t.Fatal("cannot launch private codec fixture")
			}
			defer func() { writer.Close(); _ = cmd.Wait() }()
			ctx, cancel := context.WithCancelCause(ctx)
			defer cancel(nil)
			decoder := json.NewDecoder(reader)
			var off struct{ Offer string }
			if decoder.Decode(&off) != nil {
				t.Fatal("browser could not supply its own offer")
			}
			tier, err := offerTier(off.Offer)
			if err != nil {
				t.Fatal("no compatible real browser Main receive tier")
			}
			s := tier.Settings()
			m := &qaVideoOnly{newMemoryMedia(), webnative.Info{Width: s.Width, Height: s.Height, FPS: s.FPS, Kbps: s.Kbps}}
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
			enc, err := media.OpenEncoder(s.Width, s.Height, s.FPS, s.Kbps)
			if err != nil {
				t.Fatal(err)
			}
			defer enc.Close()
			n := s.Width * s.Height
			image := make([]byte, n*3/2)
			luma := [...]byte{43, 95, 157, 215} // video-range grayscale, chroma neutral
			for y := range s.Height {
				for x := range s.Width {
					image[y*s.Width+x] = luma[2*(y/(s.Height/2))+x/(s.Width/2)]
				}
			}
			for i := n; i < len(image); i++ {
				image[i] = 128
			}
			var profile streamProfile
			for range 24 {
				enc.ForceKeyFrame()
				au, _ := enc.EncodeNV12(unsafe.Pointer(&image[0]), len(image))
				if v, ok := keyProfile(au); ok {
					profile = v
					break
				}
				time.Sleep(time.Second / time.Duration(s.FPS))
			}
			codec, err := parseOffer(off.Offer, profile, m.Info())
			if err != nil {
				t.Fatalf("real source SPS %x exceeds real browser receive capability: %v", profile, err)
			}
			p, err := newPeer(ctx, cancel, m, &inputGate{ctx: ctx, send: m.Input}, codec, nil, true)
			if err != nil {
				t.Fatal(err)
			}
			defer p.close()
			a, err := p.answer(ctx, off.Offer, codec)
			if err != nil || json.NewEncoder(writer).Encode(map[string]string{"answer": a}) != nil {
				t.Fatalf("could not return consistent Pion answer: %v", err)
			}
			type stats struct {
				Chromium, W, H, Decoded int
				Ms                      float64
				RGB                     []int
			}
			report := make(chan stats, 1)
			go func() {
				var v stats
				_ = decoder.Decode(&v)
				report <- v
			}()
			select {
			case <-p.connected:
			case <-report:
				t.Fatal("browser rejected generated answer")
			case <-ctx.Done():
				t.Fatal("no local SRTP transport before deadline")
			}
			p.live.Store(true)
			clock := time.NewTicker(time.Second / time.Duration(s.FPS))
			defer clock.Stop()
			for i := 0; ; i++ {
				select {
				case <-clock.C:
					if i%s.FPS == 0 {
						enc.ForceKeyFrame()
					}
					// Tiny moving stripe, away from the quadrant probes.
					off := (s.Height/2)*s.Width + ((i * 16) % (s.Width - 16))
					for k := range 16 {
						image[off+k] = 16 + byte(i%196)
					}
					au, _ := enc.EncodeNV12(unsafe.Pointer(&image[0]), len(image))
					if len(au) > 0 {
						key := proto.HasAnnexBIDR(au)
						if key {
							if q, ok := keyProfile(au); !ok || q != profile {
								t.Fatal("unstable native SPS/profile")
							}
						}
						if err := p.frame(key, au); err != nil {
							t.Fatal(err)
						}
					}
				case v := <-report:
					if v.W != s.Width || v.H != s.Height || v.Decoded < 1 || v.Ms < 1000 || len(v.RGB) != 4 {
						t.Fatal("private Chromium did not decode expected picture and sample interval")
					}
					f, _ := fmtParams(codec.SDPFmtpLine)
					t.Logf("Chromium=%d mode=%s configured=%dx%d@%d/%dkbps SPS=%x answer=%s n=%d interval_ms=%.1f measured_decoder_fps=%.1f probe_greys=%v", v.Chromium, mode, v.W, v.H, s.FPS, s.Kbps, profile, f["profile-level-id"], v.Decoded, v.Ms, float64(v.Decoded)*1000/v.Ms, v.RGB)
					return
				case <-ctx.Done():
					t.Fatalf("private codec stream ended: %v", context.Cause(ctx))
				}
			}
		})
	}
}
