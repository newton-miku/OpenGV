//go:build windows && mygo_retained

package main

import (
	"errors"
	"syscall"
	"testing"

	"opengv/internal/nativevideo"
)

// Headless stand-in for the renderer. Tests explicitly advance draw and
// presentation independently of both the decoder and the UI test clock.
type testRenderer struct {
	latest    *nativevideo.Frame
	minimized bool
	top       int
	scale     nativevideo.Scale
	dpi       float32
	redraws   int
}

func (r *testRenderer) Submit(frame nativevideo.Frame) bool {
	r.Clear()
	r.latest = &frame
	return true
}

func (r *testRenderer) SetLayout(top int, scale nativevideo.Scale, dpi float32) {
	r.top, r.scale, r.dpi = top, scale, dpi
}

func (r *testRenderer) SetMinimized(hidden bool) { r.minimized = hidden }
func (r *testRenderer) Redraw()                  { r.redraws++ }

func (r *testRenderer) Clear() {
	if f := r.latest; f != nil {
		if f.Handle != 0 {
			_ = syscall.CloseHandle(syscall.Handle(f.Handle))
		}
		if f.Release != nil {
			f.Release()
		}
		r.latest = nil
	}
}

func (r *testRenderer) Close() { r.Clear() }

func (r *testRenderer) draw(t *testing.T) *nativevideo.Frame {
	t.Helper()
	if r.minimized || r.latest == nil {
		t.Fatal("no drawable picture")
	}
	r.latest.OnDrawn()
	return r.latest
}

func testViewer(t *testing.T) (*viewer, *testRenderer) {
	r := new(testRenderer)
	t.Cleanup(r.Close)
	v := newViewer()
	v.attach(r)
	return v, r
}

// A minimized renderer never opens its backend. Exercise real mailbox
// replacement, ownership transfer and rejection without creating a window.
func TestWatchNativeOwnership(t *testing.T) {
	r := nativevideo.New(func() (uintptr, error) {
		t.Error("minimized renderer requested a window")
		return 0, nil
	})
	defer r.Close()
	r.SetMinimized(true)
	ready, failed := 0, 0
	f := &feed{
		submit: r.Submit, buffers: make(watchBuffers, 2), trace: new(watchTrace),
		ready: func() { ready++ }, renderFailed: func() { failed++ },
	}
	output := watchOutput{
		buffers: f.buffers,
		present: func(frame watchFrame) { f.publish(2, 2, frame) },
	}
	src := watchFrame{pixels: []byte{1, 2, 3, 4, 5, 6}}
	output.put(src)
	if len(f.buffers) != 0 || ready != 1 || f.trace.coalesced.Load() != 0 {
		t.Fatal("first submission released before replacement")
	}
	src.pixels[0] = 7
	output.put(src)
	if len(f.buffers) != 1 || f.trace.coalesced.Load() != 1 {
		t.Fatal("superseded picture was not released exactly once")
	}
	first := <-f.buffers
	if first[0] != 1 || &first[0] == &src.pixels[0] {
		t.Fatal("renderer saw the decoder's borrowed storage")
	}
	f.buffers <- first
	src.pixels[0] = 8
	output.put(src)
	if first[0] != 8 || ready != 1 || f.decoded.Load() != 3 || f.trace.coalesced.Load() != 2 ||
		f.drawn.Load() != 0 || f.presented.Load() != 0 {
		t.Fatal("expected to reuse only the released frame while minimized")
	}
	r.Clear()
	if len(f.buffers) != 2 {
		t.Fatal("clear retained a pending frame")
	}
	r.Close()
	drops := f.trace.coalesced.Load()
	output.put(src)
	if len(f.buffers) != 2 || f.decoded.Load() != 3 || f.trace.coalesced.Load() != drops ||
		ready != 1 || failed != 1 {
		t.Fatal("a rejected frame must be released without affecting stream counters")
	}
}

func TestWatchFailedFirstPicture(t *testing.T) {
	video := new(testRenderer)
	defer video.Close()
	var failed bool
	f := &feed{submit: video.Submit, trace: new(watchTrace),
		ready: func() {}, renderFailed: func() { failed = true }}
	f.publish(2, 2, watchFrame{pixels: make([]byte, 6)})
	video.latest.OnFailure(errors.New("device unavailable"))
	video.Clear()
	if !failed || f.fallback.Load() || f.trace.coalesced.Load() != 0 ||
		f.presented.Load() != 0 || f.drawn.Load() != 0 {
		t.Fatal("an NV12 failure should stop playback without reporting a draw, present or replacement")
	}
}
