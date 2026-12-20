//go:build windows && ogv_traffic_test

package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"opengv/internal/frameclock"
	"opengv/internal/nativevideo"
	"opengv/internal/proto"
)

// No screen capture, user input, client configuration or MyGo window. NVENC
// finishes the synthetic GOP before timing starts. A successful Present to a
// private DirectComposition target is not proof of monitor scan-out.
func TestNativeUHDPlayback(t *testing.T) {
	if os.Getenv("OGV_TEST_NATIVE_UHD") != "1" {
		t.Skip("requires NVENC, D3D11 decoding and DirectComposition")
	}
	t.Chdir(t.TempDir())
	for _, tc := range []struct {
		name  string
		codec byte
	}{{"h264", 0}, {"hevc", proto.HEVC}, {"av1", proto.AV1}} {
		t.Run(tc.name, func(t *testing.T) {
			src := nvencPlaybackSource(t, tc.name, tc.codec, 1, 0)
			runNativeUHD(t, src, tc.codec)
		})
	}
}

func runNativeUHD(t *testing.T, movie *uhdSource, codec byte) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	user := windows.NewLazySystemDLL("user32.dll")
	class, err := windows.UTF16PtrFromString("STATIC")
	if err != nil {
		t.Fatal(err)
	}
	const noActivate, noRedirect, popup = 0x08000000, 0x00200000, 0x80000000
	hwnd, _, winErr := user.NewProc("CreateWindowExW").Call(noActivate|noRedirect,
		uintptr(unsafe.Pointer(class)), 0, popup, 0, 0, uhdWidth, uhdHeight, 0, 0, 0, 0)
	runtime.KeepAlive(class)
	if hwnd == 0 {
		t.Fatal(winErr)
	}
	defer user.NewProc("DestroyWindow").Call(hwnd)
	if visible, _, _ := user.NewProc("IsWindowVisible").Call(hwnd); visible != 0 {
		t.Fatal("expected a never-shown target")
	}

	// Receive only from this source, with the same UDP buffer as the client.
	ip := net.IPv4(127, 0, 0, 1)
	src, err := net.ListenUDP("udp4", &net.UDPAddr{IP: ip})
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dst, err := dialSessionUDP(&net.TCPAddr{IP: ip}, uint32(src.LocalAddr().(*net.UDPAddr).Port))
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	addr := dst.LocalAddr().(*net.UDPAddr)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	control, host := net.Pipe()
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	renderer := nativevideo.New(func() (uintptr, error) { return hwnd, nil })
	clock := frameclock.New()
	p := &livePresenter{
		allowGPU:      os.Getenv("OGV_DISABLE_SHARED_VIDEO") != "1",
		pipeline:      &loopbackPipeline{clock: clock},
		scheduleVideo: renderer.Schedule,
	}
	var released atomic.Uint64
	// Only the renderer appends. Read timestamps after Close joins its worker.
	var flips []time.Time
	p.applyVideo = func(f liveFrame, _ int) []byte {
		if f.w != uhdWidth || f.h != uhdHeight {
			f.release()
			t.Errorf("unexpected output geometry: %dx%d", f.w, f.h)
			cancel()
			return nil
		}
		ok := renderer.Submit(nativevideo.Frame{
			Width: f.w, Height: f.h, NV12: f.pix, Handle: f.handle, TextureID: f.textureID,
			OnDrawn: func() { p.drawn.Add(1) },
			OnPresented: f.mark.hook(func() {
				flips = append(flips, time.Now())
				p.presented.Add(1)
			}, f.handle != 0),
			OnFailure: func(err error) {
				t.Errorf("native video: %v", err)
				cancel()
			},
			Release: func() {
				released.Add(1)
				if f.pix != nil {
					p.discardNV12(f.pix)
				}
			},
		})
		if !ok && ctx.Err() == nil {
			t.Error("renderer rejected an active frame")
			cancel()
		}
		return nil
	}
	p.apply = func(m liveSessionModel, f liveFrame) []byte {
		if f.hasImage() {
			return p.applyVideo(f, m.displayIndex)
		}
		return nil
	}

	l := &liveLink{
		frameClock: clock, ctrl: control, presenter: p, codecMask: codec,
		started: time.Now(), gapTimer: timer, decoderReady: make(chan struct{}), displayCount: 1,
	}
	server := proto.ServerInfo{Width: uhdWidth, Height: uhdHeight, FPS: uint32(movie.fps),
		BitrateKbps: uint32(movie.fps * uhdBitsPerFrame)}
	units := make(chan sessionAccessUnit, l.prepareVideoQueue(server, true))
	var workers sync.WaitGroup
	start := func(name string, run func() error) {
		workers.Go(func() {
			if err := run(); err != nil && ctx.Err() == nil {
				t.Errorf("%s: %v", name, err)
				cancel()
			}
		})
	}
	start("control", func() error {
		for {
			typ, err := proto.ReadType(host)
			if err != nil {
				return err
			}
			if typ != proto.CtrlKeyframe {
				return fmt.Errorf("unexpected control or codec fallback: %d", typ)
			}
			movie.keyframe()
		}
	})
	start("decoder", func() error { return l.decodeVideo(ctx, server, units, make(chan struct{}), true) })
	start("receiver", func() error { return l.readVideo(ctx, datagramReader(dst), units) })
	start("source", func() error {
		if err := l.waitDecoderReady(ctx); err != nil {
			return err
		}
		return movie.play(ctx, src, addr)
	})

	// Pump synchronous HWND messages even as the renderer detaches. Never
	// block the window owner on a renderer that may be waiting for it.
	poll := user.NewProc("PeekMessageW")
	var msg [8]uintptr
	pump := func() {
		poll.Call(uintptr(unsafe.Pointer(&msg)), hwnd, 0, 0, 0)
		time.Sleep(time.Millisecond)
	}
	sample := func(after time.Duration) loopbackReading {
		for ctx.Err() == nil && time.Since(l.started) < after {
			pump()
		}
		decoded, _, delays := l.decodeStats.sample()
		stages := p.pipeline.sample(l.queueDrops.Load())
		return loopbackReading{
			ElapsedMS: time.Since(l.started).Milliseconds(), Received: l.completed.Load(),
			Decoded: decoded, ReadbackMerged: delays.merged, Drawn: p.drawn.Load(),
			Presented: p.presented.Load(), QueueDrops: l.queueDrops.Load(),
			Pipeline: &stages,
		}
	}
	base, end := sample(time.Second), sample(8*time.Second)
	cancel()
	dst.Close()
	control.Close()
	host.Close()
	joined := make(chan struct{})
	go func() {
		workers.Wait()
		p.close()
		renderer.Close()
		close(joined)
	}()
	for {
		select {
		case <-joined:
			checkNativeUHD(t, l, movie.fps, base, end, flips, released.Load())
			return
		default:
			pump()
		}
	}
}

func checkNativeUHD(t *testing.T, l *liveLink, fps int, base, end loopbackReading, flips []time.Time, released uint64) {
	t.Helper()
	p := l.presenter
	submitted, coalesced := p.frameCounts()
	if p.model.conn.DecoderPath != "d3d11" {
		t.Errorf("expected D3D11 decoded output, got %q", p.model.conn.DecoderPath)
	}
	path := p.pipeline.sample(0)
	path.PressureReadback = l.pressureReadback.Load()
	if !expectedUHDPath(&path, p.allowGPU) {
		t.Errorf("unexpected presentation path: shared=%d NV12=%d automatic switch=%t", path.SharedPresents, path.NV12Presents, path.PressureReadback)
	}
	if submitted != released || uint64(len(flips)) != path.SharedPresents+path.NV12Presents ||
		l.firstWidth != uhdWidth || l.firstHeight != uhdHeight {
		t.Errorf("frame ownership or geometry: submitted=%d released=%d first=%dx%d", submitted, released, l.firstWidth, l.firstHeight)
	}
	if base.Presented == 0 || end.Presented <= base.Presented || end.Presented > uint64(len(flips)) || end.ElapsedMS <= base.ElapsedMS {
		t.Fatalf("incomplete presentation: %d -> %d", base.Presented, end.Presented)
	}
	var gaps []time.Duration
	for i := base.Presented; i < end.Presented; i++ {
		gaps = append(gaps, flips[i].Sub(flips[i-1]))
	}
	p95, longest := liveTimePercentile(gaps)
	// Include a stalled tail even if no later frame closed that gap.
	age := time.Duration(end.ElapsedMS)*time.Millisecond - flips[end.Presented-1].Sub(l.started)
	longest = max(longest, age)
	rate := func(n uint64) float64 { return 1000 * float64(n) / float64(end.ElapsedMS-base.ElapsedMS) }
	received, decoded := end.Received-base.Received, end.Decoded-base.Decoded
	presented := rate(end.Presented - base.Presented)
	t.Logf("4K/%d hidden DXGI: first=%v; steady receive/decode/draw/present=%.2f/%.2f/%.2f/%.2f fps, gaps P95/max=%v/%v; total shared/NV12=%d/%d coalesced=%d",
		fps, flips[0].Sub(l.started).Round(time.Millisecond), rate(received), rate(decoded), rate(end.Drawn-base.Drawn), presented,
		p95.Round(time.Microsecond), longest.Round(time.Microsecond), path.SharedPresents, path.NV12Presents, coalesced)
	if end.QueueDrops != base.QueueDrops || end.Pipeline.IDRRequests != 0 {
		t.Errorf("steady queue drops=%d IDR requests=%d", end.QueueDrops-base.QueueDrops, end.Pipeline.IDRRequests)
	}
	if rate(received) < .9*float64(fps) || float64(decoded+end.ReadbackMerged) < .95*float64(received) ||
		presented < .9*float64(fps) || p95 == 0 || longest >= 100*time.Millisecond {
		t.Error("native playback missed its steady-state throughput or stall budget")
	}
}
