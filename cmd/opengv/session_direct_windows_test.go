package main

import (
	"bytes"
	"crypto/sha256"
	"os"
	"runtime"
	"testing"
	"testing/synctest"
	"time"
	"unsafe"

	"opengv/internal/desktopcore"
	"opengv/internal/media"
)

type loanDecoder struct {
	*memoryDecoder
	mode  string
	loans int
	dst   []byte
}

func (d *loanDecoder) open(int, int, int, bool) (liveVideoDecoder, error) { return d, nil }

func (d *loanDecoder) FeedInto(au, dst []byte, w, h int, timed bool) (bool, media.ReadbackTiming) {
	if d.borrowed || d.ready || len(dst) != w*h*3/2 || w != d.w || h != d.h {
		panic("invalid destination or preceding picture not drained")
	}
	d.loans++
	d.feeds++
	d.dst = dst
	dst[0] = 'A'
	switch d.mode {
	case "cancel":
		time.Sleep(time.Millisecond)
	case "rebuild":
		d.rebuild.Store(true)
	case "empty":
		return false, media.ReadbackTiming{}
	case "extra":
		d.pix[0], d.ready = 'B', true
	case "resize":
		d.w, d.h, d.pix, d.ready = 6, 4, make([]byte, 36), true
		d.pix[0] = 'C'
		return false, media.ReadbackTiming{}
	}
	return true, media.ReadbackTiming{}
}

func TestSessionReadbackDirectOwnership(t *testing.T) {
	for _, tc := range []struct {
		mode, shown string
		loans, pops int
	}{
		{"direct", "IA", 1, 1}, {"empty", "I", 1, 1}, {"extra", "IAB", 1, 2},
		{"resize", "IC", 1, 2}, {"rebuild", "I", 1, 1}, {"cancel", "I", 1, 1},
		{"shared", "II", 0, 2}, {"software", "II", 0, 2}, {"fallback", "IA", 1, 1},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := &loanDecoder{memoryDecoder: decoderSample(4, 4, "d3d11"), mode: tc.mode}
				if tc.mode == "software" {
					d.path = "system-memory"
				}
				d.pix[0] = 'I'
				var shown string
				var current []byte
				r := startDecodeRig(false, false, true, d.open, func(l *liveLink) {
					p := l.presenter
					p.allowGPU = tc.mode == "shared" || tc.mode == "fallback"
					p.fallbackGPU.Store(tc.mode == "fallback")
					p.apply = func(_ liveSessionModel, f liveFrame) []byte {
						if f.pix == nil {
							return nil
						}
						if f.pix[0] == 'A' && &f.pix[0] != &d.dst[0] {
							panic("extra copy in direct handoff")
						}
						if current != nil && current[0] != shown[len(shown)-1] {
							panic("displayed slice changed before retirement")
						}
						old := current
						shown += string(f.pix[:1])
						current = f.pix
						return old
					}
				})
				defer r.cancel()
				r.send(1, true)
				r.send(2, false)
				if tc.mode == "cancel" {
					r.cancel()
					if err := <-r.done; err != nil {
						t.Fatal(err)
					}
				}
				if d.feeds != 2 || d.loans != tc.loans || d.pops != tc.pops || d.ready || d.borrowed || shown != tc.shown || r.link.decodeStats.count() != uint64(len(shown)) {
					t.Fatalf("feeds=%d loans=%d pops=%d ready=%v borrowed=%v shown=%q", d.feeds, d.loans, d.pops, d.ready, d.borrowed, shown)
				}
				if tc.mode == "rebuild" || tc.mode == "cancel" || tc.mode == "empty" {
					p := r.link.presenter
					buf := p.reserveNV12(24)
					if &buf[0] != &d.dst[0] {
						t.Fatal("unused loan was not returned")
					}
					p.discardNV12(buf)
				}
				if tc.mode == "resize" {
					d.mode = "direct"
					r.send(3, false)
					if shown != "ICA" || len(current) != 36 || d.pops != 2 {
						t.Fatal("did not adopt new output layout")
					}
				}
			})
		})
	}
}

func TestSessionReadbackDirectParkAndClose(t *testing.T) {
	var flush func()
	p := &livePresenter{schedule: func(f func()) { flush = f }}
	var displayed []byte
	p.apply = func(_ liveSessionModel, f liveFrame) []byte { old := displayed; displayed = f.pix; return old }
	send := func(b byte) {
		buf := p.reserveNV12(24)
		buf[0] = b
		p.deliver(liveFrame{w: 4, h: 4, pix: buf}, nil)
	}
	send('I')
	flush()
	p.setMinimized(true)
	send('A')
	send('B')
	buf := p.reserveNV12(24)
	buf[0] = 'X'
	if displayed[0] != 'I' || p.pending.pix[0] != 'B' {
		t.Fatal("worker lent a displayed or parked frame")
	}
	p.setMinimized(false)
	flush()
	if displayed[0] != 'B' {
		t.Fatal("latest parked frame was not restored")
	}
	p.close()
	p.discardNV12(buf)
	if p.spare[0] != nil || p.reserveNV12(24) != nil {
		t.Fatal("late loan revived closed presenter")
	}
}

// Compare every Y and UV byte with the old two-copy path on the same AUs.
// No capture, desktop windows or transport. A software fallback is not a GPU pass.
func TestSessionReadbackDirectPixels(t *testing.T) {
	if os.Getenv("OGV_TEST_MEDIA_CODEC") != "1" {
		t.Skip("set OGV_TEST_MEDIA_CODEC=1 for the Windows D3D11 readback comparison")
	}
	t.Chdir(t.TempDir())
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
	const w, h = cadenceFixtureW, cadenceFixtureH
	clip := buildCadenceFixtureEpoch(t, 60, 73)
	run := func(into bool) [][]byte {
		d, err := media.OpenDecoderPreferred(w, h, 60, true)
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		var pictures [][]byte
		hits := 0
		const size = w * h * 3 / 2
		for i, au := range clip.aus {
			var direct bool
			storage := bytes.Repeat([]byte{0xfa}, size+2)
			dst := storage[1 : 1+size]
			if into {
				dw, dh := w, h
				switch i % 8 {
				case 1:
					dw, dh = h, w // same byte count, different geometry
				case 2:
					dst = dst[:size-1]
				}
				direct, _ = d.FeedInto(au, dst, dw, dh, i%2 == 0)
				if direct && (i == 0 || dw != w || len(dst) != size) {
					t.Fatalf("used invalid target at %d", i)
				}
				if storage[0] != 0xfa || storage[len(storage)-1] != 0xfa {
					t.Fatal("destination overflow")
				}
			} else {
				d.Feed(au)
			}
			if d.TakeRecoveryRequest() || d.RecoveryError() != nil {
				t.Fatal("unexpected decoder rebuild")
			}
			if direct {
				pictures = append(pictures, dst)
				hits++
			}
			for {
				ptr, dw, dh, n, ok := d.NextRawSized()
				if !ok {
					break
				}
				if ptr == nil || dw != w || dh != h || n != size {
					t.Fatal("invalid queued picture")
				}
				pictures = append(pictures, bytes.Clone(unsafe.Slice((*byte)(ptr), n)))
				d.Pop()
			}
			if d.Pending() != 0 || int(d.OutCount()) != len(pictures) || int(d.InCount()) != i+1 || d.ErrCount() != 0 {
				t.Fatalf("decoder counts after AU %d", i)
			}
		}
		if d.Path() != "d3d11" {
			t.Skip("hardware output unavailable")
		}
		if into && hits < 20 {
			t.Fatalf("only %d direct outputs", hits)
		}
		t.Logf("direct mode=%t: pictures=%d direct=%d", into, len(pictures), hits)
		return pictures
	}
	base, actual := run(false), run(true)
	if len(base) != len(actual) || len(base) < 24 {
		t.Fatalf("frames: %d vs %d", len(base), len(actual))
	}
	for i := range base {
		if !bytes.Equal(base[i], actual[i]) {
			t.Fatalf("pixel mismatch at %d", i)
		}
	}
}

// Feed the exact same moving stripe sequence twice, comparing all Y and UV
// pixels by digest. The only permitted omission is a verified predecessor.
func TestSessionReadbackDirectUHDPairs(t *testing.T) {
	if os.Getenv("OGV_TEST_UHD_READBACK_PIXELS") != "1" {
		t.Skip("requires UHD D3D11 decoding and a synthetic encoder")
	}
	t.Chdir(t.TempDir())
	t.Setenv("OGV_TEST_UHD_FPS", "144")
	stream := newUHDSource(t)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := media.Init(); err != nil {
		t.Fatal(err)
	}
	defer media.Shutdown()
	const w, h = uhdWidth, uhdHeight
	dst := make([]byte, w*h*3/2)
	var baseline [][32]byte
	for _, pair := range []bool{false, true} {
		d, err := media.OpenDecoderPreferred(w, h, stream.fps, true)
		if err != nil {
			t.Fatal(err)
		}
		compared, omitted := 0, 0
		observe := func(b []byte) {
			got := sha256.Sum256(b)
			if !pair {
				baseline = append(baseline, got)
			} else if at := compared + omitted; at >= len(baseline) || baseline[at] != got {
				t.Fatalf("wrong Y/UV digest at picture %d", at)
			}
			compared++
		}
		finish := false
		clip := stream.gop[:40]
		for i, au := range clip {
			switch {
			case finish:
				finish = false
				result, direct, _ := d.FinishReadbackInto(au, dst, w, h, i%3 == 0)
				if result == media.ReadbackReplaced {
					if !direct {
						t.Fatal("validated successor missed its destination")
					}
					omitted++
					observe(dst)
				} else if direct || result == media.ReadbackAborted {
					t.Fatalf("unexpected finish: %d direct=%t", result, direct)
				}
			case pair && i+1 < len(clip) && d.Path() == "d3d11" && desktopcore.AVCReadbackPPS(au) >= 0 &&
				desktopcore.AVCReadbackPPS(au) == desktopcore.AVCReadbackPPS(clip[i+1]):
				d.FeedReadbackPair(au, true)
				finish = true
			default:
				d.Feed(au)
			}
			if d.TakeRecoveryRequest() || d.RecoveryError() != nil {
				t.Fatal("unexpected recovery")
			}
			for {
				ptr, dw, dh, n, ok := d.NextRawSized()
				if !ok {
					break
				}
				if dw != w || dh != h || n != len(dst) || ptr == nil {
					t.Fatal("wrong queued layout")
				}
				observe(unsafe.Slice((*byte)(ptr), n))
				d.Pop()
			}
		}
		if finish || d.Path() != "d3d11" || d.ErrCount() != 0 || int(d.InCount()) != len(clip) || int(d.OutCount()) != compared ||
			pair && (omitted < 8 || compared+omitted != len(baseline)) {
			t.Fatalf("in=%d out=%d compared=%d omitted=%d baseline=%d path=%s", d.InCount(), d.OutCount(), compared, omitted, len(baseline), d.Path())
		}
		t.Logf("pair=%t input=%d validated outputs=%d retained predecessors replaced=%d", pair, len(clip), compared, omitted)
		d.Close()
	}
}
