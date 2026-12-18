package main

import (
	"image"
	"sync"
	"time"

	"opengv/internal/nativevideo"
	"opengv/internal/proto"
)

// One route per window stream generation. Neither the decoder nor the poll
// timer may read a MyGo view. A steady stream can advance while the UI is busy.
type appVideo struct {
	submit    func(nativevideo.Frame) bool
	presented func()
	failed    func(error)

	mu        sync.Mutex
	closed    bool
	shown     bool
	size      image.Point
	blocked   bool
	repeat    func()
	delay     time.Duration
	previewAt time.Time
	timer     *time.Timer
}

// notePresented runs on the native render thread. The UI may still be
// waiting to apply the corresponding dimensions, so this is a separate bit
// from appProxy.presented.
func (v *appVideo) notePresented() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed || v.shown {
		return false
	}
	v.shown = true
	return true
}

func (v *appVideo) wasPresented() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.shown && !v.closed
}

func (v *appVideo) active() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return !v.closed
}

// The UI supplies a snapshot when issuing a pull. Never repeat resize hints.
func (v *appVideo) configure(size image.Point, blocked bool, delay time.Duration, previewAt time.Time, repeat func()) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.closed {
		v.previewAt = previewAt
		v.size, v.blocked, v.delay, v.repeat = size, blocked, delay, repeat
	}
}

// An armed timer owns a copy of the last plain pull. Leave it intact:
// without that request even a static source cannot send the next idle
// reply. Clearing repeat routes that reply back to the UI for a new policy.
func (v *appVideo) interrupt() {
	if v != nil {
		v.mu.Lock()
		v.repeat = nil
		v.mu.Unlock()
	}
}

func (v *appVideo) cancel(closeStream bool) bool {
	if v == nil {
		return false
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.closed = v.closed || closeStream
	v.repeat = nil
	if v.timer == nil {
		return false
	}
	v.timer.Stop()
	v.timer = nil
	return true
}

func (v *appVideo) steady(f proto.AppWindowFrame, size image.Point) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed || v.repeat == nil || f.Native != nil || f.InputBlocked != v.blocked ||
		(f.Status != proto.WindowIdle && (f.Status != proto.WindowImage || size != v.size ||
			!v.previewAt.IsZero() && !time.Now().Before(v.previewAt))) {
		return false
	}
	// A close, focus or restore can take this timer without racing an
	// old callback. The next pull remains subject to the wire request gate.
	if v.timer != nil {
		v.timer.Stop()
	}
	repeat := v.repeat
	var next *time.Timer
	next = time.AfterFunc(v.delay, func() {
		v.mu.Lock()
		defer v.mu.Unlock()
		if v.timer == next {
			v.timer = nil
			repeat() // non-blocking channel send, serialized with close
		}
	})
	v.timer = next
	return true
}

// The UI receives only dimensions, metadata and a small picker thumbnail.
// A slow, unmounted or hidden UI never owns a full-size picture.
func (a *appWorkspace) deliverApp(f proto.AppWindowFrame, pic *image.RGBA, post func(func())) {
	value, _ := a.videos.Load(f.WindowStream)
	video, _ := value.(*appVideo)
	if video == nil {
		return
	}
	var size image.Point
	if pic != nil {
		size = pic.Rect.Size()
	}
	if !video.steady(f, size) {
		if !video.active() {
			return
		}
		var thumb *image.RGBA
		if pic != nil {
			thumb = appThumbnail(pic)
		}
		post(func() { a.applyAppFrame(video, f, size, thumb) })
	}
	if pic != nil {
		// A synchronous post may retire or replace this route. The renderer
		// is bound to one instance and serializes Submit with its own Close.
		// Never hold video.mu across a potential render callback.
		if current, _ := a.videos.Load(f.WindowStream); current != video || !video.active() {
			return
		}
		video.submit(nativevideo.Frame{
			Width: size.X, Height: size.Y, RGBA: pic.Pix,
			OnPresented: video.presented, OnFailure: video.failed,
		})
	}
}
