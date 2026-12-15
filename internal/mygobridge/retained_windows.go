//go:build windows && mygo_retained

package bridge

import (
	"sync"

	"github.com/egoist/mygo/internal/imagesrc"
	"github.com/egoist/mygo/internal/scene"
	_ "github.com/egoist/mygo/ui" // Register the frame hook before Enable.
)

// Even an empty source needs Frame called on its first paint to get a wakeup.
func init() { imagesrc.Enable() }

// RetainedVideo is a single-viewer image source. Mount its zero value in
// a sized ui.Image. Only Frame requires MyGo's paint thread.
type RetainedVideo struct {
	imagesrc.Mark
	mu         sync.Mutex
	latest     *Video
	invalidate func()
	unread     bool
	closed     bool
	dropped    uint64
}

var _ imagesrc.Frames = (*RetainedVideo)(nil)

// Publish rejects nil or incomplete frames and returns false after Close.
// On success it takes ownership of frame, including its pixel storage.
// Never recycle that storage: an older scene may still reference it.
func (r *RetainedVideo) Publish(frame *Video) bool {
	if frame == nil || frame.img == nil || frame.drawn == nil {
		return false
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return false
	}
	if r.unread {
		r.dropped++
	}
	r.latest, r.unread = frame, true
	// One request per paint, even if the viewer disappears. Take it before
	// unlocking: a concurrent paint can already be arming the next one.
	wake := r.invalidate
	r.invalidate = nil
	r.mu.Unlock()
	if wake != nil {
		wake()
	}
	return true
}

// Frame samples the latest image and arms the next paint atomically. The
// last paint replaces the previous viewer, even before the first publish.
func (r *RetainedVideo) Frame(key any, invalidate func()) *scene.Image {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil
	}
	r.invalidate = invalidate
	r.unread = false
	if r.latest == nil {
		return nil
	}
	return r.latest.Frame(key, invalidate)
}

// Size reports the most recently published dimensions, or zero if empty.
func (r *RetainedVideo) Size() (float32, float32) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.latest == nil {
		return 0, 0
	}
	return r.latest.Size()
}

// Dropped counts frames superseded before Frame sampled them.
func (r *RetainedVideo) Dropped() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.dropped
}

// Close detaches the viewer permanently without scheduling a paint. A wake
// already taken by Publish can finish; MyGo checks the element's generation.
func (r *RetainedVideo) Close() {
	r.mu.Lock()
	r.closed = true
	r.latest, r.invalidate, r.unread = nil, nil, false
	r.mu.Unlock()
}
