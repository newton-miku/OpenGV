package nativevideo

import (
	"errors"
	"runtime"
	"sync"
	"time"
)

// surface belongs to the renderer's OS thread, including device creation,
// recovery, swap chain resizing, presentation and final COM releases.
type surface interface {
	draw(Frame, int) error
	close()
}

type layout struct {
	top   int
	scale Scale
	dpi   float32
}

// Renderer owns one active picture (for resize/restore of a still desktop)
// and a single replaceable pending picture. No GUI or decoder lock is held
// across a driver call or a callback.
type Renderer struct {
	mu                               sync.Mutex
	wake, done                       chan struct{}
	layout                           layout
	closed, minimized, clear, redraw bool
	pending                          Frame
	drain                            func() bool
}

// New resolves the composition HWND on the render thread when first drawing
// and after device loss. The caller owns the window and its hierarchy.
func New(target func() (uintptr, error)) *Renderer {
	return startRenderer(func() (surface, error) {
		hwnd, err := target()
		if err != nil {
			return nil, err
		}
		b, err := openBackend(hwnd)
		if err != nil {
			return nil, err
		}
		return b, nil
	})
}

func startRenderer(open func() (surface, error)) *Renderer {
	r := &Renderer{wake: make(chan struct{}, 1), done: make(chan struct{}), layout: layout{dpi: 1}}
	go r.run(open)
	return r
}

func (r *Renderer) signal() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// Schedule lets an existing latest-frame mailbox hand off on this worker.
// Only the wake travels here. The decoder can still supersede its picture
// until the worker is ready to draw. drain may itself call Submit.
func (r *Renderer) Schedule(drain func() bool) {
	r.mu.Lock()
	if !r.closed {
		r.drain = drain
		r.signal()
	}
	r.mu.Unlock()
}

func (r *Renderer) Submit(f Frame) bool {
	if !f.valid() {
		f.release()
		return false
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		f.release()
		return false
	}
	old := r.pending
	r.pending = f
	if !r.minimized {
		r.signal()
	}
	r.mu.Unlock()
	old.release()
	return true
}

// SetLayout takes a physical top inset and pixels per DIP for original size.
// Redraw also covers resizes where neither the inset nor the scale changed.
func (r *Renderer) SetLayout(top int, scale Scale, dpi float32) {
	if !(dpi > 0 && dpi <= 16) {
		dpi = 1
	}
	if scale > Original {
		scale = Contain
	}
	next := layout{max(top, 0), scale, dpi}
	r.mu.Lock()
	if r.layout != next {
		r.layout = next
		r.redraw = true
		r.signal()
	}
	r.mu.Unlock()
}

func (r *Renderer) Redraw() {
	r.mu.Lock()
	r.redraw = true
	r.signal()
	r.mu.Unlock()
}

func (r *Renderer) SetMinimized(on bool) {
	r.mu.Lock()
	if r.minimized != on {
		r.minimized = on
		if !on {
			r.redraw = true
		}
		r.signal()
	}
	r.mu.Unlock()
}

// Clear also detaches the DirectComposition visual, including a frame
// already flipped by the GPU. A later Submit starts a new stream.
func (r *Renderer) Clear() {
	r.mu.Lock()
	old := r.pending
	r.pending = Frame{}
	r.clear = true
	r.signal()
	r.mu.Unlock()
	old.release()
}

// Close waits for any in-flight draw and releases both frames. Call it
// outside render callbacks, before reusing the native window.
func (r *Renderer) Close() {
	r.mu.Lock()
	r.closed = true
	r.drain = nil
	r.signal()
	r.mu.Unlock()
	<-r.done
}

func (r *Renderer) run(open func() (surface, error)) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(r.done)
	var active Frame
	var sequence uint64
	var b surface
	detach := func() {
		if b != nil {
			b.close()
			b = nil
		}
	}
	defer detach()
	defer active.release()
	var retry <-chan time.Time
	var recoveries int
	for {
		retryDue := false
		select {
		case <-r.wake:
		case <-retry:
			retryDue = true
		}
		// Consume model-only notifications even when a window is minimized.
		r.mu.Lock()
		drain := r.drain
		r.drain = nil
		r.mu.Unlock()
		if drain != nil {
			drain()
		}

		r.mu.Lock()
		if r.closed {
			last := r.pending
			r.pending = Frame{}
			r.mu.Unlock()
			last.release()
			return
		}
		// After device loss the delay applies to reopening the surface.
		// Keep coalescing frames and layout changes until the timer fires.
		// Busy and occluded draws still have a surface and can be superseded.
		if b == nil && retry != nil && !retryDue && !r.clear {
			r.mu.Unlock()
			continue
		}
		clear := r.clear
		r.clear = false
		minimized := r.minimized
		l := r.layout
		var next Frame
		redraw := r.redraw || retryDue
		if !minimized {
			next, r.pending = r.pending, Frame{}
			r.redraw = false
		}
		r.mu.Unlock()
		// Submit inside drain can leave a wake after we take its frame.
		// Keep the timer across empty wakes and model-only notifications.
		if clear || minimized || redraw || next.Width != 0 {
			retry = nil
		}
		if clear {
			detach()
			active.release()
			recoveries = 0
		}
		if minimized {
			continue
		}
		if next.Width != 0 {
			active.release()
			active = next
			// Windows may recycle a closed NT handle, even for the same
			// shared slot. Retries and resizes keep this frame identity.
			sequence++
			active.sequence = sequence
			// Present may be busy even after Draw succeeded. Count each
			// stage once, including a frame that had to retry its import.
			if active.OnDrawn != nil {
				active.OnDrawn = sync.OnceFunc(active.OnDrawn)
			}
		} else if !redraw || active.Width == 0 {
			continue
		}
		active.Scale, active.DPI = l.scale, l.dpi
		var err error
		if b == nil {
			b, err = open()
		}
		if err == nil {
			err = b.draw(active, l.top)
		}
		switch {
		case err == nil:
			// A busy import can return before Draw. Keep the one-shot
			// callback until the first successful Present.
			active.OnDrawn = nil
			recoveries = 0
			if presented := active.OnPresented; presented != nil {
				active.OnPresented = nil
				presented()
			}
			continue
		case errors.Is(err, ErrOccluded):
			retry = time.After(125 * time.Millisecond)
			continue
		case errors.Is(err, ErrBusy):
			retry = time.After(time.Millisecond)
			continue
		case !errors.Is(err, ErrShared):
			detach()
			if recoveries < 2 {
				recoveries++
				retry = time.After(time.Duration(recoveries) * 20 * time.Millisecond)
				continue
			}
		}
		// A fallback submitted by OnFailure starts a new recovery cycle.
		recoveries = 0
		if failed := active.OnFailure; failed != nil {
			failed(err)
		}
		active.release()
	}
}
