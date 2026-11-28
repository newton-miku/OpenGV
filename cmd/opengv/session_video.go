package main

import "opengv/internal/proto"

const (
	sessionFrameWindow  = 8
	sessionMaxFragments = 4096 // up to 5.5 MiB for a single access unit
)

type sessionAccessUnit struct {
	id   uint16
	data []byte
}

type sessionPartialFrame struct {
	chunks [][]byte
	got    int
	bytes  int
}

type sessionAssembler struct {
	newest  uint16
	started bool
	pending map[uint16]*sessionPartialFrame
	done    map[uint16]struct{}
}

// push returns a complete access unit, the number of incomplete frames
// displaced by the receive window, and whether the datagram was well formed.
func (a *sessionAssembler) push(datagram []byte) (unit sessionAccessUnit, evicted uint64, valid bool) {
	h, ok := proto.ParseVideoFrag(datagram)
	if !ok || h.FragCount == 0 || h.FragCount > sessionMaxFragments || h.FragIdx >= h.FragCount ||
		h.PayloadLen == 0 || h.PayloadLen > proto.VideoMTU || len(datagram) != 10+int(h.PayloadLen) {
		return unit, 0, false
	}
	valid = true
	if !a.started {
		a.pending = make(map[uint16]*sessionPartialFrame)
		a.done = make(map[uint16]struct{})
		a.newest, a.started = h.FrameID, true
	} else if int16(h.FrameID-a.newest) > 0 {
		a.newest = h.FrameID
		for id := range a.pending {
			if a.newest-id > sessionFrameWindow {
				delete(a.pending, id)
				evicted++
			}
		}
		for id := range a.done {
			if a.newest-id > sessionFrameWindow {
				delete(a.done, id)
			}
		}
	} else if a.newest-h.FrameID > sessionFrameWindow {
		return unit, evicted, valid
	}
	if _, seen := a.done[h.FrameID]; seen {
		return unit, evicted, valid
	}
	p := a.pending[h.FrameID]
	if p == nil {
		p = &sessionPartialFrame{chunks: make([][]byte, h.FragCount)}
		a.pending[h.FrameID] = p
	} else if len(p.chunks) != int(h.FragCount) {
		return unit, evicted, false
	}
	if p.chunks[h.FragIdx] != nil {
		return unit, evicted, valid
	}
	p.chunks[h.FragIdx] = append([]byte(nil), datagram[10:]...)
	p.got++
	p.bytes += int(h.PayloadLen)
	if p.got == len(p.chunks) {
		delete(a.pending, h.FrameID)
		a.done[h.FrameID] = struct{}{}
		unit = sessionAccessUnit{id: h.FrameID, data: make([]byte, 0, p.bytes)}
		for _, chunk := range p.chunks {
			unit.data = append(unit.data, chunk...)
		}
	}
	return unit, evicted, valid
}

// sessionVideoOrder never submits a late access unit to the decoder. After a
// gap (or a local queue drop) dependent pictures are skipped until an IDR.
// This deliberately prefers low latency over waiting for out-of-order frames.
type sessionVideoOrder struct {
	last    uint16
	seen    bool
	waitIDR bool
}

func (o *sessionVideoOrder) accept(id uint16, key bool) (decode, requestKey bool) {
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

func sessionHasIDR(au []byte) bool {
	return proto.HasAnnexBIDR(au)
}
