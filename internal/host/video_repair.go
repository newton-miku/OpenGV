package host

import (
	"sync"
	"sync/atomic"
	"time"

	"opengv/internal/proto"
)

const (
	videoRepairMaxBytes = proto.MaxRepairFragments * proto.VideoMTU
	videoRepairTTL      = 40 * time.Millisecond
	videoRepairGap      = 10 * time.Millisecond
	videoRepairRate     = 8
	videoRepairBusy     = ^uint64(0)
)

// One zero-value cache per control session.
type videoRepairCache struct {
	// High 48 bits: local send order across wire ID wrap and resets.
	// Low 16 bits: newest wire ID, even if its payload could not be cached.
	head   atomic.Uint64
	frames [2]videoRepairFrame

	// Only take uses this lock. The video path never waits for a reader.
	reader   sync.Mutex
	observed time.Time
	replies  [videoRepairRate]time.Time
	sent     uint64
}

type videoRepairFrame struct {
	// Zero is empty. A published serial can be checked out exclusively
	// without waiting; busy slots are never read or overwritten.
	ready atomic.Uint64
	id    uint16
	at    time.Time
	nal   []byte
}

// Call only after every fragment of id was written in full.
func (c *videoRepairCache) remember(id uint16, nal []byte, now time.Time) {
	// Announce even unrepairable frames. If the destination is pinned,
	// the new ID still shadows any older copy without evicting the other ID.
	head := c.head.Load()
	seq := (head >> 16) + 1
	if !c.head.CompareAndSwap(head, seq<<16|uint64(id)) {
		return // reset or another producer won
	}
	f := &c.frames[seq%2]
	old := f.ready.Load()
	if old >= seq || !f.ready.CompareAndSwap(old, videoRepairBusy) {
		return
	}

	f.id, f.at, f.nal = id, now, f.nal[:0]
	if len(nal) > proto.VideoMTU && len(nal) <= videoRepairMaxBytes {
		if len(nal) > cap(f.nal) {
			capacity := min(videoRepairMaxBytes, max(len(nal), 2*cap(f.nal)))
			f.nal = make([]byte, 0, capacity)
		}
		f.nal = append(f.nal, nal...)
	}
	f.ready.Store(seq)
}

func (c *videoRepairCache) reset() {
	// Invalidate both serials, including in-flight writes. Reuse the buffers
	// but never reset the session's response budget or clock high-water mark.
	c.head.Add(2 << 16)
}

// Only the newest send or its immediate predecessor can match. The slot
// must still be checked for publication and the exact wire ID.
func (c *videoRepairCache) candidate(id uint16) uint64 {
	head := c.head.Load()
	seq := head >> 16
	if seq != 0 && uint16(head) != id {
		seq--
	}
	return seq
}

func (c *videoRepairCache) takeSerial(req proto.VideoRepair, seq uint64, now time.Time) (first, last []byte) {
	if seq == 0 || !req.Valid() {
		return nil, nil
	}
	c.reader.Lock()
	defer c.reader.Unlock()

	if now.Before(c.observed) {
		return nil, nil
	}
	c.observed = now
	n := c.sent
	if n > 0 && now.Sub(c.replies[(n-1)%videoRepairRate]) < videoRepairGap {
		return nil, nil
	}
	if n >= videoRepairRate && now.Sub(c.replies[n%videoRepairRate]) < time.Second {
		return nil, nil
	}

	f := &c.frames[seq%2]
	if c.candidate(req.FrameID) != seq || !f.ready.CompareAndSwap(seq, videoRepairBusy) {
		return nil, nil
	}
	defer f.ready.Store(seq)
	age := now.Sub(f.at)
	count := (len(f.nal) + proto.VideoMTU - 1) / proto.VideoMTU
	if f.id != req.FrameID || age < 0 || age > videoRepairTTL || count != int(req.FragCount) {
		return nil, nil
	}

	first = videoRepairPacket(req, req.First, f.nal)
	if req.Last != req.First {
		last = videoRepairPacket(req, req.Last, f.nal)
	}
	if c.candidate(req.FrameID) != seq {
		return nil, nil // reset, evicted or replaced while copying
	}
	f.nal = f.nal[:0] // consumed
	c.replies[n%videoRepairRate] = now
	c.sent++
	return first, last
}

func videoRepairPacket(req proto.VideoRepair, index uint16, nal []byte) []byte {
	off := int(index) * proto.VideoMTU
	chunk := nal[off:min(off+proto.VideoMTU, len(nal))]
	hdr := proto.VideoFragHdr{
		FrameID: req.FrameID, FragIdx: index, FragCount: req.FragCount, PayloadLen: uint16(len(chunk)),
	}.Marshal()
	packet := make([]byte, len(hdr)+len(chunk))
	copy(packet, hdr)
	copy(packet[len(hdr):], chunk)
	return packet
}
