package desktopcore

import (
	"sync/atomic"
	"time"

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
	// Local only: nonzero if an assembled dependent waited for a reference.
	HeldAt time.Time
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
	done         map[uint16]bool // true: completed, false: displaced or superseded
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

// DiscardBefore retires older fragments after the consumer accepts a complete
// replacement frame. A delayed acceptance outside the window is a no-op.
// Receivers that count late completions and evictions leave this unused.
func (a *Assembler) DiscardBefore(id uint16) {
	if !a.done[id] {
		return
	}
	// Walk only the older part of the current window, including gaps whose
	// first fragment may still arrive. Push expires these marks on advance.
	for age := uint16(frameWindow); age > a.newest-id; age-- {
		old := a.newest - age
		if !a.done[old] {
			a.discard(old)
			a.done[old] = false
		}
	}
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
	// Set only by the producer. A positive limit below the channel's
	// capacity ends the initial decoder warm-up allowance without moving
	// the queue or waiting for the consumer.
	QueueLimit int
	pressure   atomic.Uint64
	assembler  Assembler
	keyID      uint16 // latest superseding keyframe in the receive window
	haveKey    bool
	held       AccessUnit // one dependent that beat its unfinished reference
	// Only the assembler touches the maps. The decoder may sample this
	// watermark: zero means released, otherwise undelivered tail ID + 1.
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

// ReferenceWaitStart is zero unless a complete dependent is waiting for
// its unfinished predecessor. Only the producer may inspect it.
func (r *Receiver) ReferenceWaitStart() time.Time { return r.held.HeldAt }

// ReferenceWaitID distinguishes consecutive holds in the same clock tick.
// Frame zero is valid; use ReferenceWaitStart to tell if a hold exists.
func (r *Receiver) ReferenceWaitID() uint16 { return r.held.ID }

// TakePressureDrops counts real FIFO contention since the last sample.
// A superseding IDR, an expired held unit or a stale packet is not proof
// of decoder load, even though it belongs in the total discarded count.
func (r *Receiver) TakePressureDrops() uint64 { return r.pressure.Swap(0) }

// Push never waits for the decoder. The queue must have capacity >= 1, one
// reader and no other producer, and must not be closed during Push.
// A valid packet may be incomplete, stale or a duplicate. Completed reports
// assembly, not subsequent release behind a reference. Evicted counts lost
// partial frames; dropped counts complete units lost to queue pressure,
// expiry or keyframe replacement, including a rejected late arrival.
func (r *Receiver) Push(packet []byte, queue chan AccessUnit) (valid, completed bool, evicted, dropped uint64) {
	return PushAs(r, packet, queue, func(u AccessUnit) AccessUnit { return u })
}

// PushAs is Push for a consumer with its own queued unit type. Wrap is called
// in queue order, possibly on a later Push, and can transfer payloads without copying.
func PushAs[T any](r *Receiver, packet []byte, queue chan T, wrap func(AccessUnit) T) (valid, completed bool, evicted, dropped uint64) {
	previous, started := r.assembler.newest, r.assembler.started
	u, evicted, valid := r.assembler.Push(packet)
	if !valid {
		return false, false, evicted, 0
	}
	limit := cap(queue)
	if r.QueueLimit > 0 && r.QueueLimit < limit {
		limit = r.QueueLimit
	}
	newest := r.assembler.newest
	if r.haveKey && newest-r.keyID > frameWindow {
		r.haveKey = false
	}
	if r.held.Data != nil && newest-r.held.ID > frameWindow {
		// A jump can evict both the reference and its completed successor.
		r.held = AccessUnit{}
		dropped++
	}
	if u.Data == nil {
		if !started || previous != newest {
			r.tail.Store(uint32(newest) + 1)
		}
		if evicted != 0 && r.held.Data != nil && r.assembler.pending[r.held.ID-1] == nil {
			// The reference was evicted. Let Order report the gap.
			dropped = offerUnit(r, queue, limit, wrap(r.held), false)
			r.held = AccessUnit{}
		}
		return true, false, evicted, dropped
	}
	// Even a spare slot is needed by the new chain. A superseded frame
	// cannot be decoded and could later push the recovery key out of the FIFO.
	if r.haveKey && int16(u.ID-r.keyID) < 0 {
		return true, true, evicted, 1
	}

	_, key, body := proto.UnpackVideo(u.Data)
	var successor AccessUnit
	if held := r.held; held.Data != nil {
		switch {
		case u.ID+1 == held.ID:
			successor, r.held = held, AccessUnit{}
		case int16(u.ID-held.ID) < 0:
			// An earlier completion may precede the pair, but must not
			// release the dependent or spend its reserved slot. Only a
			// completion between them (not the held one) makes it late.
			if !key && len(queue)+1 >= limit {
				return true, true, evicted, 1
			}
			for id := u.ID + 1; id != held.ID; id++ {
				if r.assembler.done[id] {
					return true, true, evicted, 1
				}
			}
		default:
			r.held = AccessUnit{}
			if key {
				dropped++ // Supersede the held unit without exposing the gap.
			} else {
				// Don't wait through a newer completion.
				dropped = offerUnit(r, queue, limit, wrap(held), false)
			}
		}
	}
	// Neither a partial successor nor one waiting for this reference
	// has reached the decoder, so neither makes this unit late.
	late := false
	if successor.Data == nil && r.held.Data == nil {
		late = u.ID != newest && r.assembler.hasNewerComplete(u.ID)
		// Only defer a dependent that Order would otherwise reject.
		// Charge its usual FIFO slot, even while waiting for the reference.
		if !late && !key && body != nil && limit >= 2 && r.assembler.pending[u.ID-1] != nil {
			dropped += reserveSlot(r, queue, limit)
			u.HeldAt = time.Now()
			r.held = u
			if u.ID == newest {
				r.tail.Store(uint32(u.ID) + 1)
			}
			return true, true, evicted, dropped
		}
	}
	if u.ID == newest {
		r.tail.Store(0)
	}

	if key && !late {
		r.keyID, r.haveKey = u.ID, true
		for n := len(queue); n > 0; n-- {
			select {
			case <-queue:
				dropped++
			default:
			}
		}
	}
	dropped += offerUnit(r, queue, limit, wrap(u), late)
	if successor.Data != nil {
		// The reference gets the reserved slot first. If both don't fit,
		// keep the decodable prefix and leave the idle watermark armed.
		if offerUnit(r, queue, limit, wrap(successor), true) != 0 {
			r.pressure.Add(1)
			return true, true, evicted, dropped + 1
		}
		if successor.ID == newest {
			r.tail.Store(0)
		}
	}
	return true, true, evicted, dropped
}

func offerUnit[T any](r *Receiver, queue chan T, limit int, item T, keepPrefix bool) uint64 {
	if keepPrefix {
		// Evicting the head for a late unit or a dependent could lose
		// the last keyframe on a still desktop.
		if len(queue) >= limit {
			return 1
		}
		queue <- item
		return 0
	}
	dropped := reserveSlot(r, queue, limit)
	queue <- item
	return dropped
}

// Only this producer can fill a free slot. More than one eviction is
// needed only if the decoder did not catch up during warm-up.
func reserveSlot[T any](r *Receiver, queue chan T, limit int) (drops uint64) {
	for len(queue) >= limit {
		select {
		case <-queue:
			drops++
			r.pressure.Add(1)
		default: // The reader already made room.
			return drops
		}
	}
	return drops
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
