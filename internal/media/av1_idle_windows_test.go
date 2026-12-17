//go:build windows && ogv_traffic_test

package media

import (
	"crypto/sha256"
	"os"
	"runtime"
	"testing"
	"time"
	"unsafe"

	"opengv/internal/proto"
)

// A private moving GOP is decoded three times. Two pauses precede dependent
// pictures; no new key or network delimiter can hide a delayed output.
// Compare the paused frame and every successor, including direct loans,
// then verify burst replacements and ordered restoration against the same GOP.
func TestAV1IdleDelivery(t *testing.T) {
	if os.Getenv("OGV_TEST_AV1_IDLE") != "1" {
		t.Skip("requires NVENC and a D3D11 AV1 decoder")
	}
	testModernReadback(t, proto.AV1)
}

func TestHEVCReadbackDelivery(t *testing.T) {
	if os.Getenv("OGV_TEST_HEVC_READBACK") != "1" {
		t.Skip("requires NVENC and a D3D11 HEVC decoder")
	}
	testModernReadback(t, proto.HEVC)
}

func testModernReadback(t *testing.T, codec byte) {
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
	const w, h, fps, count = 3840, 2160, 144, 16
	var stream [count][]byte
	func() {
		c := &Capture{}
		defer c.Close()
		for i := range stream {
			if _, ok := TestRepaint(true, 2, i, false); !ok {
				t.Fatal("missing synthetic texture", i)
			}
			if i == 0 {
				if !NvencOpenFormat(fps, 60000, codec) {
					t.Fatal(NvencErr())
				}
				defer NvencClose()
			}
			tag := uint64(i) + 1
			au, key, status, receipt := NvencEncodeTracked(i == 0, tag)
			if status != 1 || receipt != tag || key != (i == 0) || len(au) == 0 {
				t.Fatalf("encode %d: key=%t status=%d receipt=%d", i, key, status, receipt)
			}
			stream[i] = append([]byte(nil), au...)
		}
	}()
	var sums [count][sha256.Size]byte
	buf := make([]byte, w*h*3/2)
	for pass := range 3 {
		func() {
			avc, err := OpenDecoderPreferred(w, h, fps, true)
			if err != nil {
				t.Fatal(err)
			}
			// Match the worker's one native decoder: open over the
			// as-yet unused AVC bootstrap, without closing it in between.
			d, err := OpenModernDecoder(w, h, fps, true, codec)
			if err != nil {
				avc.Close()
				t.Fatal(err)
			}
			defer d.Close()
			take := func(i int) [sha256.Size]byte {
				t.Helper()
				p, width, height, n, ok := d.NextRawSized()
				if !ok || p == nil || width != w || height != h || n != len(buf) {
					t.Fatalf("pass %d frame %d missing or invalid", pass, i)
				}
				sum := sha256.Sum256(unsafe.Slice((*byte)(p), n))
				d.Pop()
				return sum
			}
			replaced := uint32(0)
			for i, au := range stream {
				if pass == 1 && (i == 5 || i == 10) {
					time.Sleep(2100 * time.Millisecond)
				}
				var sum [sha256.Size]byte
				switch {
				case pass == 2 && (i == 2 || i == 4 || i == 6 || i == 8 || i == 12):
					// No copy or visible output on the first submission.
					result, timing := d.FeedTimed(au, true, true)
					if _, _, _, _, extra := d.NextRawSized(); result != ReadbackHeld || timing.Maps != 0 || extra ||
						d.InCount() != uint32(i+1) || d.OutCount()+replaced != uint32(i) {
						t.Fatalf("frame %d not held: result=%v maps=%d extra=%t in/out=%d/%d", i, result, timing.Maps, extra, d.InCount(), d.OutCount())
					}
					continue
				case pass == 2 && (i == 3 || i == 5 || i == 9 || i == 13):
					result, ok, timing := d.FinishReadbackInto(au, buf, w, h, true)
					if result != ReadbackReplaced || !ok || timing.Maps != 1 {
						t.Fatalf("frame %d result=%v direct=%t maps=%d", i, result, ok, timing.Maps)
					}
					replaced++
					sum = sha256.Sum256(buf)
				case pass == 2 && i == 7:
					// A normal feed is not permission to skip its predecessor.
					d.Feed(au)
					if take(i-1) != sums[i-1] {
						t.Fatal("unpaired predecessor was not restored")
					}
					sum = take(i)
				case pass == 2 && i == 10:
					time.Sleep(550 * time.Millisecond)
					if result := d.FeedReadbackPair(au, true); result != ReadbackPlain {
						t.Fatalf("idle wake was diverted to a pair: result=%v", result)
					}
					sum = take(i)
				case i%2 == 1 || pass == 2 && i == 0:
					ok, timing := d.FeedInto(au, buf, w, h, true)
					if !ok || timing.Maps != 1 {
						t.Fatalf("pass %d frame %d direct=%t maps=%d", pass, i, ok, timing.Maps)
					}
					sum = sha256.Sum256(buf)
				default:
					d.Feed(au)
					sum = take(i)
				}
				if _, _, _, _, ok := d.NextRawSized(); ok || d.Path() != "d3d11" || d.TakeRecoveryRequest() ||
					d.RecoveryError() != nil || d.InCount() != uint32(i+1) || d.OutCount()+replaced != d.InCount() || d.ErrCount() != 0 {
					t.Fatalf("pass %d frame %d path=%s in=%d out=%d extra=%t", pass, i, d.Path(), d.InCount(), d.OutCount(), ok)
				}
				if pass == 0 {
					sums[i] = sum
				} else if sum != sums[i] || i > 0 && sum == sums[i-1] {
					t.Fatalf("pass %d frame %d stale or mismatched output", pass, i)
				}
			}
		}()
	}
}
