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

// A private moving GOP is decoded twice. Two pauses precede dependent
// pictures; no new key or network delimiter can hide a delayed output.
// Compare the paused frame and every successor, including direct loans.
func TestAV1IdleDelivery(t *testing.T) {
	if os.Getenv("OGV_TEST_AV1_IDLE") != "1" {
		t.Skip("requires NVENC and a D3D11 AV1 decoder")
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
				if !NvencOpenFormat(fps, 60000, proto.AV1) {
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
	for pass := range 2 {
		func() {
			avc, err := OpenDecoderPreferred(w, h, fps, true)
			if err != nil {
				t.Fatal(err)
			}
			// Match the worker's one native decoder: open AV1 over the
			// as-yet unused AVC bootstrap, without closing it in between.
			d, err := OpenModernDecoder(w, h, fps, true, proto.AV1)
			if err != nil {
				avc.Close()
				t.Fatal(err)
			}
			defer d.Close()
			for i, au := range stream {
				if pass == 1 && (i == 5 || i == 10) {
					time.Sleep(2100 * time.Millisecond)
				}
				var sum [sha256.Size]byte
				if i%2 == 1 {
					ok, timing := d.FeedInto(au, buf, w, h, true)
					if !ok || timing.Maps != 1 {
						t.Fatalf("pass %d frame %d direct=%t maps=%d", pass, i, ok, timing.Maps)
					}
					sum = sha256.Sum256(buf)
				} else {
					d.Feed(au)
					p, width, height, n, ok := d.NextRawSized()
					if !ok || p == nil || width != w || height != h || n != len(buf) {
						t.Fatalf("pass %d frame %d missing or invalid", pass, i)
					}
					sum = sha256.Sum256(unsafe.Slice((*byte)(p), n))
					d.Pop()
				}
				if _, _, _, _, ok := d.NextRawSized(); ok || d.Path() != "d3d11" || d.TakeRecoveryRequest() ||
					d.RecoveryError() != nil || d.InCount() != uint32(i+1) || d.OutCount() != d.InCount() || d.ErrCount() != 0 {
					t.Fatalf("pass %d frame %d path=%s in=%d out=%d extra=%t", pass, i, d.Path(), d.InCount(), d.OutCount(), ok)
				}
				if pass == 0 {
					sums[i] = sum
				} else if sum != sums[i] || i > 0 && sum == sums[i-1] {
					t.Fatal("stale or mismatched output after idle", i)
				}
			}
		}()
	}
}
