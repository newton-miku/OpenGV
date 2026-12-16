//go:build windows && mygo_retained

package main

import (
	"slices"
	"testing"
)

func TestWatchOutputHiddenBurst(t *testing.T) {
	var shown []watchFrame
	out := watchOutput{present: func(frame watchFrame) { shown = append(shown, frame) }}
	pixels := make([]byte, 6)
	out.put(watchFrame{pixels: pixels})
	out.setHidden(true)
	for i := 1; i <= 144; i++ {
		pixels[0] = byte(i)
		out.put(watchFrame{pixels: pixels})
	}
	if len(shown) != 1 {
		t.Fatalf("published %d frames while hidden, want 0", len(shown)-1)
	}
	if n := testing.AllocsPerRun(144, func() { out.put(watchFrame{pixels: pixels}) }); n != 0 {
		t.Fatalf("hidden NV12 frame: %v allocations after warm-up", n)
	}
	pixels[0] = 0 // The codec can reuse its storage immediately after Pop.
	out.setHidden(false)
	out.setHidden(false)
	if len(shown) != 2 || shown[0].pixels[0] != 0 || shown[1].pixels[0] != 144 {
		t.Fatal("restore must publish the last picture once without another packet", shown)
	}
	pixels[0] = 145
	out.put(watchFrame{pixels: pixels})
	if len(shown) != 3 || shown[1].pixels[0] != 144 || shown[2].pixels[0] != 145 {
		t.Fatal("visible playback stalled or overwrote the retained picture", shown)
	}
}

func TestWatchOutputHiddenTextureOwnership(t *testing.T) {
	var shown []watchFrame
	var closed []uintptr
	out := watchOutput{
		present:      func(frame watchFrame) { shown = append(shown, frame) },
		closeTexture: func(handle uintptr) { closed = append(closed, handle) },
	}
	out.setHidden(true)
	raw := watchFrame{pixels: make([]byte, 6)}
	out.put(raw)
	if len(shown) != 1 {
		t.Fatal("minimizing before the first frame should not time out the session")
	}
	out.put(watchFrame{handle: 1})
	out.put(watchFrame{handle: 2})
	out.put(raw)
	out.put(watchFrame{handle: 3, id: 33})
	out.setHidden(false)
	out.setHidden(true)
	out.put(watchFrame{handle: 4})
	out.discard() // End the session while hidden, without presenting again.
	out.setHidden(false)
	if len(shown) != 2 || shown[1].handle != 3 || shown[1].id != 33 || shown[1].pixels != nil {
		t.Fatal("expected only the first frame and the restored texture", shown)
	}
	if !slices.Equal(closed, []uintptr{1, 2, 4}) {
		t.Fatal("must close only superseded or abandoned handles, once each", closed)
	}
}
