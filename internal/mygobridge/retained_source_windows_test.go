//go:build windows && mygo_retained

package bridge

import (
	"sync"
	"sync/atomic"
	"testing"
)

func retainedNV12(y byte, drawn *atomic.Uint64) *Video {
	return NV12(2, 2, []byte{y, y, y, y, 128, 128}, drawn, new(atomic.Uint64))
}

func TestRetainedVideoLatest(t *testing.T) {
	var r RetainedVideo
	var drawn atomic.Uint64
	if w, h := r.Size(); w != 0 || h != 0 || r.Publish(nil) || r.Publish(&Video{}) || r.Publish(retainedNV12(16, nil)) {
		t.Fatal("expected empty zero value and rejection of incomplete frames")
	}
	r.Publish(retainedNV12(235, &drawn))
	black := retainedNV12(16, &drawn)
	wantBlack := black.img
	r.Publish(black)
	if w, h := r.Size(); w != 2 || h != 2 || r.Dropped() != 1 || drawn.Load() != 0 {
		t.Fatal("pre-mount publishes should retain only the latest frame without drawing")
	}
	wakes := 0
	wake := func() { wakes++ }
	old := r.Frame(1, wake)
	if old != wantBlack || r.Frame(1, wake) != old || drawn.Load() != 1 {
		t.Fatal("repainting must keep image identity and count a frame only once")
	}
	const burst = 256
	for range burst {
		r.Publish(retainedNV12(16, &drawn))
	}
	white := NV12(4, 2, []byte{235, 235, 235, 235, 235, 235, 235, 235, 128, 128, 128, 128}, &drawn, new(atomic.Uint64))
	wantWhite := white.img
	r.Publish(white)
	if w, h := r.Size(); w != 4 || h != 2 || wakes != 1 || r.Dropped() != burst+1 {
		t.Fatalf("burst: size=%vx%v wakes=%d dropped=%d", w, h, wakes, r.Dropped())
	}
	latest := r.Frame(1, wake)
	r.Close()
	if latest != wantWhite || drawn.Load() != 2 || latest.Pixels()[0] < 230 {
		t.Fatal("did not draw the latest frame")
	}
	if old.W != 2 || old.H != 2 || old.Surface.Planes[0].Pix[0] != 16 || old.Pixels()[0] > 20 {
		t.Fatal("replacement or shutdown mutated an image still held by a scene")
	}
}

func TestRetainedVideoViewerAndClose(t *testing.T) {
	var r RetainedVideo
	var drawn atomic.Uint64
	stale := func() { t.Error("stale viewer invalidated") }
	if r.Frame("old", stale) != nil {
		t.Fatal("unexpected initial frame")
	}
	wakes := 0
	r.Frame("new", func() { wakes++ })
	if r.Publish(nil) || wakes != 0 || !r.Publish(retainedNV12(16, &drawn)) || wakes != 1 {
		t.Fatal("only the new viewer should be notified on the first valid publish")
	}
	r.Frame("new", stale)
	r.Frame("new", nil)
	r.Publish(retainedNV12(235, &drawn))
	r.Frame("new", stale)
	r.Close()
	r.Close()
	rejected := retainedNV12(16, &drawn)
	if r.Frame("late", stale) != nil || r.Publish(rejected) || rejected.counted {
		t.Fatal("closed source accepted a frame or retained the last image")
	}
	if w, h := r.Size(); w != 0 || h != 0 || r.Dropped() != 0 || drawn.Load() != 2 {
		t.Fatal("close should clear dimensions and preserve counters")
	}
}

func TestRetainedVideoPaintDuringWake(t *testing.T) {
	var r RetainedVideo
	var drawn atomic.Uint64
	started, release := make(chan struct{}), make(chan struct{})
	r.Frame("old", func() {
		close(started)
		<-release
	})
	done := make(chan bool)
	go func() { done <- r.Publish(retainedNV12(16, &drawn)) }()
	<-started
	// A paint can happen before the publisher returns from posting. Its
	// replacement callback must survive the old notification completing.
	wakes := 0
	first := r.Frame("new", func() {
		wakes++
		r.Close() // Shutdown must not wait for this callback.
	})
	close(release)
	if !<-done || first == nil || !r.Publish(retainedNV12(235, &drawn)) || wakes != 1 {
		t.Fatal("lost wakeup across a concurrent paint")
	}
	if r.Frame(nil, nil) != nil || drawn.Load() != 1 || r.Dropped() != 0 {
		t.Fatal("closing with a pending paint should discard, not draw, its frame")
	}
}

func TestRetainedVideoConcurrentPublish(t *testing.T) {
	var r RetainedVideo
	var drawn atomic.Uint64
	wakes := make(chan struct{}, 1)
	wake := func() {
		select {
		case wakes <- struct{}{}:
		default:
			t.Error("multiple outstanding paint requests")
		}
	}
	r.Frame(1, wake)
	const producers, frames = 4, 256
	var wg sync.WaitGroup
	for range producers {
		wg.Go(func() {
			for i := range frames {
				if !r.Publish(retainedNV12(byte(i), &drawn)) {
					t.Error("publish failed")
					return
				}
			}
		})
	}
	last := retainedNV12(235, &drawn)
	wantLast := last.img
	go func() {
		wg.Wait()
		r.Publish(last)
		close(wakes)
	}()
	// Consume only on request: a missed wakeup would strand the last frame.
	var sawLast bool
	for range wakes {
		img := r.Frame(1, wake)
		sawLast = img == wantLast
		if w, h := r.Size(); img == nil || w != 2 || h != 2 {
			t.Error("inconsistent frame or size")
		}
	}
	r.Close()
	if !sawLast || drawn.Load()+r.Dropped() != producers*frames+1 {
		t.Fatalf("last=%t drawn=%d dropped=%d", sawLast, drawn.Load(), r.Dropped())
	}
}

func TestRetainedVideoConcurrentClose(t *testing.T) {
	var drawn atomic.Uint64
	for range 64 {
		var r RetainedVideo
		wakes := 0
		r.Frame(1, func() { wakes++ })
		frame := retainedNV12(16, &drawn)
		var published bool
		var wg sync.WaitGroup
		wg.Go(func() { published = r.Publish(frame) })
		r.Close()
		wg.Wait()
		// Either the publish won and took the one wake, or Close won and
		// left ownership with the producer. A late paint can never revive it.
		if (published && wakes != 1) || (!published && wakes != 0) {
			t.Fatalf("published=%t wakes=%d", published, wakes)
		}
		if r.Frame(1, nil) != nil || r.Publish(retainedNV12(235, &drawn)) {
			t.Fatal("closed source revived")
		}
	}
}
