//go:build windows && mygo_retained

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"reflect"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	bridge "github.com/egoist/mygo/opengvbridge"
	"opengv/internal/desktopcore"
	"opengv/internal/nat"
	"opengv/internal/proto"
	"opengv/internal/streamhud"
)

func TestWatchLoopbackMetricsScope(t *testing.T) {
	for _, flag := range []string{"", "0", "true", "1"} {
		t.Setenv("OGV_LOOPBACK_METRICS", flag)
		for _, addr := range []string{"127.0.0.1:42", "[::1]:42"} {
			if (newWatchTrace(addr, io.Discard) != nil) != (flag == "1") {
				t.Fatalf("trace gate for %s with flag %q", addr, flag)
			}
		}
	}
	t.Setenv("OGV_LOOPBACK_METRICS", "1")
	for _, addr := range []string{
		"", "localhost:42", "127.0.0.1", "127.0.0.1:0", "[::1%2]:42", "[::ffff:127.0.0.1]:42",
		"127.0.0.1.example:42", "192.168.1.2:42", "[fd00::1]:42", "169.254.1.2:42", "203.0.113.1:42",
	} {
		if newWatchTrace(addr, io.Discard) != nil {
			t.Fatalf("unexpected trace for %q", addr)
		}
	}
}

// A private pipe handle stands in for a decoder-owned texture. Neither
// Frame nor the overlay callback opens it on a GPU.
type traceWatchCodec struct {
	stillWatchCodec
	id uint64
}

func (c *traceWatchCodec) TakeTexture() (uintptr, uint64, int, int) {
	if !c.ready || !c.sharing {
		return 0, 0, 0, 0
	}
	var r, w syscall.Handle
	if err := syscall.CreatePipe(&r, &w, nil, 0); err != nil {
		return 0, 0, 0, 0 // the shared-path assertion below must fail
	}
	syscall.CloseHandle(w)
	c.id++
	return uintptr(r), c.id, 2, 2
}

func TestWatchLoopbackCounters(t *testing.T) {
	t.Setenv("OGV_LOOPBACK_METRICS", "1")
	for _, shared := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			var buf bytes.Buffer
			hidden := make(chan bool, 1)
			f := &feed{video: new(bridge.RetainedVideo), hidden: hidden, ready: func() {},
				report: func(streamhud.Sample) {}, trace: newWatchTrace("127.0.0.1:42", &buf)}
			defer f.video.Close()
			link := &stillWatchLink{stalledWatchLink: stalledWatchLink{
				closed: make(chan struct{}), video: make(chan []byte, 1), control: make(chan nat.DesktopMessage, 1),
			}}
			dec := new(traceWatchCodec)
			decode := func(ctx context.Context, _ proto.ServerInfo, queue <-chan desktopcore.AccessUnit, request func() error) error {
				return f.decodeFrames(ctx, queue, request, dec, 2, 2, shared)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- f.play(ctx, link, proto.ServerInfo{}, decode) }()
			push := func(id uint16) {
				h := proto.VideoFragHdr{FrameID: id, FragCount: 1, PayloadLen: 4}
				link.video <- append(h.Marshal(), 0, 0, 1, 0x65)
				synctest.Wait()
			}
			tick := func() { time.Sleep(time.Second); synctest.Wait() }
			want := map[string]uint64{
				"HWND": 42, "Hidden": 0, "ElapsedMS": 2000,
				"Received": 2, "Decoded": 1, "Submitted": 1, "Coalesced": 0,
				"Drawn": 1, "Presented": 0, "LastShared": 0, "LastPresented": 0,
			}
			check := func() {
				t.Helper()
				tick()
				var got map[string]uint64
				if json.Unmarshal(buf.Bytes(), &got) != nil || !maps.Equal(got, want) {
					t.Fatalf("shared=%t: got %+v, want %+v", shared, got, want)
				}
				buf.Reset()
			}
			dec.buffer = true
			push(1)
			tick()
			if buf.Len() != 0 {
				t.Fatal("diagnostics before the UI supplied its HWND")
			}
			dec.buffer = false
			push(2)
			f.trace.hwnd.Store(42)
			first := f.video.Frame(nil, nil)
			// A buffered input is received but not decoded; a paint alone
			// is not DXGI feedback. One HUD interval was already consumed.
			check()
			hidden <- true
			synctest.Wait()
			push(3)
			push(4)
			want["ElapsedMS"], want["Hidden"], want["Received"], want["Decoded"] = 3000, 1, 4, 3
			if shared {
				want["LastShared"] = 3
			}
			check()
			hidden <- false
			synctest.Wait()
			last := f.video.Frame(nil, nil)
			if last == nil || last == first {
				t.Fatal("restore did not publish the parked frame")
			}
			want["ElapsedMS"], want["Hidden"], want["Submitted"], want["Drawn"] = 4000, 0, 2, 2
			// Exercise the actual per-image callback when build-video adds
			// it. A delayed present must still name its own decoder output.
			if cb := reflect.ValueOf(first).Elem().FieldByName("VideoPresent"); cb.IsValid() {
				cb.Interface().(func(bool))(true)
				want["Presented"], want["LastPresented"] = 1, 1
				check()
				present := reflect.ValueOf(last).Elem().FieldByName("VideoPresent").Interface().(func(bool))
				present(true)
				present(true)
				want["ElapsedMS"], want["Presented"], want["LastPresented"] = 5000, 2, 3
			}
			check()
			cancel()
			if err := <-done; err != context.Canceled {
				t.Fatal(err)
			}
		})
	}
}
