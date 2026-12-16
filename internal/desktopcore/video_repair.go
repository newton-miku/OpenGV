package desktopcore

import "opengv/internal/proto"

// MissingReference reports one or two missing fragments of the held unit's
// immediate predecessor. Only the PushAs producer may query this snapshot,
// once when the held ID or its nonzero start time changes. Reading it
// neither consumes the hold nor restarts the reorder grace.
func (r *Receiver) MissingReference() (proto.VideoRepair, bool) {
	if r.held.Data == nil {
		return proto.VideoRepair{}, false
	}
	id := r.held.ID - 1
	if r.haveKey && int16(id-r.keyID) < 0 {
		return proto.VideoRepair{}, false
	}

	// PushAs holds only a complete dependent. Window and byte pressure
	// evictions remove its reference from pending, even across ID wrap.
	p := r.assembler.pending[id]
	if p == nil || len(p.chunks) > proto.MaxRepairFragments {
		return proto.VideoRepair{}, false
	}
	missing := len(p.chunks) - p.got
	if missing < 1 || missing > 2 {
		return proto.VideoRepair{}, false
	}

	req := proto.VideoRepair{FrameID: id, FragCount: uint16(len(p.chunks))}
	found := 0
	for i, chunk := range p.chunks {
		if chunk != nil {
			continue
		}
		if found == 0 {
			req.First = uint16(i)
		}
		req.Last = uint16(i)
		found++
		if found == missing {
			return req, req.Valid()
		}
	}
	return proto.VideoRepair{}, false
}
