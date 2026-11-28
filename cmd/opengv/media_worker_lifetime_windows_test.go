package main

import (
	"context"
	"runtime"
	"testing"
	"time"
	"unsafe"

	"opengv/internal/media"
	"opengv/internal/proto"
)

// Closing the local viewer must never close another admitted sender in this process.
// This exercises two OS threads and generated data; no display or peer is opened.
func TestReceiverShutdownPreservesLocalEncoder(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("OGV_HW_DECODE", "0")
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
	const w, h, fps = 320, 192, 30
	enc, err := media.OpenEncoder(w, h, fps, 1200)
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	pixels := make([]byte, w*h*3/2)
	for i := range pixels {
		if i < w*h {
			pixels[i] = byte(64 + (i%w)/4)
		} else {
			pixels[i] = 128
		}
	}
	requirePicture := func(stage string) {
		t.Helper()
		for end := time.Now().Add(2 * time.Second); time.Now().Before(end); {
			enc.ForceKeyFrame()
			au, _ := enc.EncodeNV12(unsafe.Pointer(&pixels[0]), len(pixels))
			if sessionHasIDR(au) {
				return
			}
			time.Sleep(4 * time.Millisecond)
		}
		t.Fatalf("sender no longer produced IDR: %s", stage)
	}
	requirePicture("before viewer close")
	link := &liveLink{presenter: qualityPrefPresenter(), videoOnly: true}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	finished := make(chan error, 1)
	go func() {
		finished <- link.decodeVideo(ctx, proto.ServerInfo{Width: w, Height: h, FPS: fps}, make(chan sessionAccessUnit), make(chan struct{}))
	}()
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("viewer did not release its own decoder")
	}
	requirePicture("after viewer close")
}
