package desktopcore

import (
	"sync/atomic"

	"opengv/internal/proto"
)

const (
	frameWindow  = 8
	MaxFragments = 4096
	// Bound all pending payload together to one maximum-sized access unit.
	maxPendingBytes = MaxFragments * proto.VideoMTU
)

// AccessUnit owns its completed payload; it does not alias the input datagrams.
type AccessUnit struct {
	ID   uint16
	Data []byte
}

type partialFrame struct {
	chunks [][]byte
	got    int
	bytes  int
}

// Assembler reassembles v1 video fragments. Use one zero value per stream.
type Assembler struct {
	pendingBytes int
	newest       uint16
	started      bool
	pending      map[uint16]*partialFrame
	done         map[uint16]bool // true: completed, false: displaced by byte pressure
}

// Push returns a complete access unit, the number of incomplete frames
// displaced by the receive window or byte budget, and whether the datagram was well formed.
func (a *Assembler) Push(datagram []byte) (unit AccessUnit, evicted uint64, valid bool) {
	h, ok := proto.ParseVideoFrag(datagram)
	if !ok || h.FragCount == 0 || h.FragCount > MaxFragments || h.FragIdx >= h.FragCount ||
		h.PayloadLen == 0 || h.PayloadLen > proto.VideoMTU || len(datagram) != 10+int(h.PayloadLen) {
		return unit, 0, false
	}
	valid = true
	if !a.started {
		a.pending = make(map[uint16]*partialFrame)
		a.done = make(map[uint16]bool)
		a.newest, a.started = h.FrameID, true
	} else if int16(h.FrameID-a.newest) > 0 {
		a.newest = h.FrameID
		for id := range a.pending {
			if a.newest-id > frameWindow {
				a.discard(id)
				evicted++
			}
		}
		for id := range a.done {
			if a.newest-id > frameWindow {
				delete(a.done, id)
			}
		}
	} else if a.newest-h.FrameID > frameWindow {
		return unit, evicted, valid
	}
	if _, seen := a.done[h.FrameID]; seen {
		return unit, evicted, valid
	}
	payload := datagram[10:]
	p := a.pending[h.FrameID]
	if p != nil {
		if len(p.chunks) != int(h.FragCount) {
			return unit, evicted, false
		}
		if p.chunks[h.FragIdx] != nil {
			return unit, evicted, valid
		}
	} else if h.FragCount == 1 {
		// A single fragment needs an owned payload, not a pending frame.
		unit = AccessUnit{ID: h.FrameID, Data: make([]byte, len(payload))}
		copy(unit.Data, payload)
		a.done[h.FrameID] = true
		return unit, evicted, valid
	}
	// The last arrival fills the only empty slot, not necessarily the last
	// index. Copy it directly into the unit without charging pending bytes.
	if p != nil && p.got+1 == len(p.chunks) {
		a.discard(h.FrameID)
		a.done[h.FrameID] = true
		unit = AccessUnit{ID: h.FrameID, Data: make([]byte, 0, p.bytes+len(payload))}
		for _, chunk := range p.chunks {
			if chunk == nil {
				chunk = payload
			}
			unit.Data = append(unit.Data, chunk...)
		}
		return unit, evicted, valid
	}
	// Prefer newer frames on pressure. Remember a displaced frame so its
	// remaining fragments cannot keep allocating and displacing useful work.
	for a.pendingBytes+len(payload) > maxPendingBytes {
		oldest := h.FrameID
		for id := range a.pending {
			if a.newest-id > a.newest-oldest {
				oldest = id
			}
		}
		a.discard(oldest)
		a.done[oldest] = false
		evicted++
		if oldest == h.FrameID {
			return unit, evicted, valid
		}
	}
	// Don't allocate a potentially large chunk table for a rejected frame.
	if p == nil {
		p = &partialFrame{chunks: make([][]byte, h.FragCount)}
		a.pending[h.FrameID] = p
	}
	p.chunks[h.FragIdx] = make([]byte, len(payload))
	copy(p.chunks[h.FragIdx], payload)
	a.pendingBytes += len(payload)
	p.got++
	p.bytes += len(payload)
	return unit, evicted, valid
}

func (a *Assembler) hasNewerComplete(id uint16) bool {
	// All entries are within frameWindow of newest, even across wrap.
	for other, complete := range a.done {
		if complete && int16(other-id) > 0 {
			return true
		}
	}
	return false
}

func (a *Assembler) discard(id uint16) {
	// Under pressure the oldest frame can be the incoming first fragment.
	if p := a.pending[id]; p != nil {
		a.pendingBytes -= p.bytes
		delete(a.pending, id)
	}
}

// Receiver assembles fragments and queues complete access units for one stream.
// Its zero value is ready for use by a single producer.
type Receiver struct {
	assembler Assembler
	// Only the assembler touches the maps. The decoder may sample this
	// watermark: zero means complete, otherwise newest incomplete ID + 1.
	tail atomic.Uint32
}

// IdleRefresh is sampled by the decoder every 500 ms. A still desktop
// may never send a successor to a lost final fragment. Wait a full tick
// for reordering before requesting another keyframe. Stop after three
// idle attempts rather than starting a permanent control loop.
type IdleRefresh struct {
	last     uint32
	attempts int
}

func (p *IdleRefresh) Due(r *Receiver, awaitingOutput bool) bool {
	tail := r.tail.Load()
	stalled := tail != 0 && tail == p.last
	p.last = tail
	// A new frame ID, or even a complete access unit, is not proof of
	// recovery. Once started, keep the same budget until the decoder
	// resets this value on actual output or a new display epoch.
	if p.attempts == 0 && !awaitingOutput && !stalled {
		return false
	}
	if p.attempts >= 3 {
		return false
	}
	p.attempts++
	return true
}

// Push never waits for the decoder. The queue must have capacity >= 1, one
// reader and no other producer, and must not be closed during Push.
// A valid packet may be incomplete, stale or a duplicate. Evicted counts
// incomplete frames lost in assembly; dropped counts complete units lost to
// queue pressure or keyframe replacement, including a rejected late arrival.
func (r *Receiver) Push(packet []byte, queue chan AccessUnit) (valid, completed bool, evicted, dropped uint64) {
	return PushAs(r, packet, queue, func(u AccessUnit) AccessUnit { return u })
}

// PushAs is Push for a consumer with its own queued unit type. Wrap is called
// only for complete units and can transfer the payload without copying it.
func PushAs[T any](r *Receiver, packet []byte, queue chan T, wrap func(AccessUnit) T) (valid, completed bool, evicted, dropped uint64) {
	previous, started := r.assembler.newest, r.assembler.started
	u, evicted, valid := r.assembler.Push(packet)
	if valid {
		switch {
		case u.Data != nil && u.ID == r.assembler.newest:
			r.tail.Store(0)
		case !started || previous != r.assembler.newest:
			r.tail.Store(uint32(r.assembler.newest) + 1)
		}
	}
	if u.Data == nil {
		return valid, false, evicted, 0
	}

	// A partial successor isn't in the FIFO. Only a newer completion
	// prevents a keyframe from superseding the queued reference chain.
	late := u.ID != r.assembler.newest && r.assembler.hasNewerComplete(u.ID)
	if len(queue) > 0 && !late {
		if _, key, _ := proto.UnpackVideo(u.Data); key {
			for n := len(queue); n > 0; n-- {
				select {
				case <-queue:
					dropped++
				default:
				}
			}
		}
	}
	item := wrap(u)
	select {
	case queue <- item:
	default:
		// A full FIFO cannot put a late unit before a newer completion.
		// Evicting its head could lose the last keyframe on a still desktop.
		if late {
			return valid, true, evicted, 1
		}
		// Favor recent frames. Order detects any gap at decode time.
		select {
		case <-queue:
			dropped++
		default: // The reader already made room.
		}
		// Only this producer can fill the free slot.
		queue <- item
	}
	return valid, true, evicted, dropped
}

// Order never submits a late access unit to the decoder. After a
// gap (or a local queue drop) dependent pictures are skipped until an IDR.
// This deliberately prefers low latency over waiting for out-of-order frames.
type Order struct {
	last    uint16
	seen    bool
	waitIDR bool
}

func (o *Order) Accept(id uint16, key bool) (decode, requestKey bool) {
	if o.seen && int16(id-o.last) <= 0 {
		return false, false
	}
	if !o.seen || id != o.last+1 {
		o.waitIDR = true
	}
	o.last, o.seen = id, true
	if key {
		o.waitIDR = false
	}
	return !o.waitIDR, o.waitIDR
}

// Lost requires a fresh IDR without allowing late frames past the high-water mark.
func (o *Order) Lost() { o.waitIDR = true }

// BeginAt starts a new decoder epoch with first eligible frame id.
func (o *Order) BeginAt(id uint16) { *o = Order{last: id - 1, seen: true, waitIDR: true} }

// Last returns the sequence high-water mark (zero before the first frame).
func (o *Order) Last() uint16 { return o.last }
