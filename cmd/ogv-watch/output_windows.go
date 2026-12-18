//go:build windows && mygo_retained

package main

type watchFrame struct {
	pixels []byte
	handle uintptr
	id     uint64
	serial uint64 // loopback decoder output number, independent of reusable texture IDs
}

// Only buffers released by the renderer enter this bounded cache. A parked
// picture can reuse its own storage immediately, before the next Pop.
type watchBuffers chan []byte

func (p watchBuffers) clone(src []byte) []byte {
	var dst []byte
	select {
	case dst = <-p:
	default:
	}
	return append(dst[:0], src...)
}

// Owned by the decoder thread. Keep decoding reference frames while hidden,
// but hand the renderer only the newest picture when the window returns.
type watchOutput struct {
	hidden, started bool
	buffers         watchBuffers
	pending         watchFrame
	present         func(watchFrame)
	closeTexture    func(uintptr)
}

func (o *watchOutput) put(frame watchFrame) {
	if frame.pixels != nil {
		// Pop invalidates the decoder's bytes. Only an unpublished buffer
		// may be overwritten; present takes ownership of the slice.
		if o.pending.pixels != nil {
			frame.pixels = append(o.pending.pixels[:0], frame.pixels...)
		} else {
			frame.pixels = o.buffers.clone(frame.pixels)
		}
	}
	if o.hidden && o.started {
		o.discard()
		o.pending = frame
		return
	}
	// Even an initially minimized session must satisfy the first-frame timeout.
	o.started = true
	o.present(frame)
}

func (o *watchOutput) setHidden(hidden bool) {
	o.hidden = hidden
	if !hidden && (o.pending.handle != 0 || o.pending.pixels != nil) {
		o.present(o.pending) // An idle desktop may never send another frame.
		o.pending = watchFrame{}
	}
}

func (o *watchOutput) discard() {
	if o.pending.handle != 0 {
		o.closeTexture(o.pending.handle)
	}
	o.pending = watchFrame{}
}
