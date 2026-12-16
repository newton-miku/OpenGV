package host

import (
	"bytes"
	"sync"
	"testing"
	"time"

	"opengv/internal/proto"
)

func cachedRepairReq(id, count, first, last uint16) proto.VideoRepair {
	return proto.VideoRepair{FrameID: id, FragCount: count, First: first, Last: last}
}

func (c *videoRepairCache) take(req proto.VideoRepair, now time.Time) ([]byte, []byte) {
	return c.takeSerial(req, c.candidate(req.FrameID), now)
}

func checkCachedRepairPacket(t *testing.T, packet []byte, req proto.VideoRepair, index uint16, nal []byte) {
	t.Helper()
	off := int(index) * proto.VideoMTU
	want := nal[off:min(off+proto.VideoMTU, len(nal))]
	hdr, ok := proto.ParseVideoFrag(packet)
	if !ok || hdr.FrameID != req.FrameID || hdr.FragIdx != index || hdr.FragCount != req.FragCount ||
		len(packet) != 10+len(want) || int(hdr.PayloadLen) != len(want) || !bytes.Equal(packet[10:], want) {
		t.Fatalf("frame %d fragment %d: bad packet, header=%+v size=%d, want %d payload bytes",
			req.FrameID, index, hdr, len(packet), len(want))
	}
}

func wantCachedRepair(t *testing.T, c *videoRepairCache, req proto.VideoRepair, now time.Time, nal []byte) {
	t.Helper()
	first, last := c.take(req, now)
	checkCachedRepairPacket(t, first, req, req.First, nal)
	if req.First != req.Last {
		checkCachedRepairPacket(t, last, req, req.Last, nal)
	} else if last != nil {
		t.Fatal("single fragment returned a second packet")
	}
}

func missCachedRepair(t *testing.T, c *videoRepairCache, req proto.VideoRepair, now time.Time) {
	t.Helper()
	if first, last := c.take(req, now); first != nil || last != nil {
		t.Fatalf("unexpected repair for %+v at %v: %d, %d bytes", req, now, len(first), len(last))
	}
}

func TestVideoRepairCachePackets(t *testing.T) {
	const mtu = proto.VideoMTU
	for _, tt := range []struct {
		name string
		size int
		req  proto.VideoRepair
	}{
		{"one-byte-tail", mtu + 1, cachedRepairReq(0, 2, 1, 1)},
		{"full-tail", 2 * mtu, cachedRepairReq(1, 2, 1, 1)},
		{"nonadjacent", 3*mtu + 17, cachedRepairReq(65535, 4, 0, 3)},
		{"max", proto.MaxRepairFragments * mtu, cachedRepairReq(2, 256, 1, 255)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var c videoRepairCache
			var now time.Time
			nal := make([]byte, tt.size)
			for i := range nal {
				nal[i] = byte(i*13 + i/mtu)
			}
			original := bytes.Clone(nal)
			c.remember(tt.req.FrameID, nal, now)
			clear(nal)
			wantCachedRepair(t, &c, tt.req, now, original)
			other := cachedRepairReq(tt.req.FrameID, tt.req.FragCount, 0, 0)
			missCachedRepair(t, &c, other, now.Add(10*time.Millisecond))
		})
	}
}

func TestVideoRepairCacheNoAlias(t *testing.T) {
	var c videoRepairCache
	var now time.Time
	req := cachedRepairReq(7, 2, 0, 1)
	nal := bytes.Repeat([]byte{0x5a}, 2*proto.VideoMTU)
	c.remember(7, nal, now)
	first, last := c.take(req, now)
	checkCachedRepairPacket(t, first, req, 0, nal)
	checkCachedRepairPacket(t, last, req, 1, nal)
	first[10] ^= 0xff
	if nal[0] != 0x5a || last[10] != 0x5a {
		t.Fatal("packet aliases input or second fragment")
	}
	a, b := bytes.Clone(first), bytes.Clone(last)
	clear(nal)
	c.reset()
	c.remember(8, nal, now)
	c.remember(9, nal, now)
	if !bytes.Equal(first, a) || !bytes.Equal(last, b) {
		t.Fatal("returned packets changed on slot reuse")
	}
}

func TestVideoRepairCacheWrapAndReset(t *testing.T) {
	var c videoRepairCache
	var now time.Time
	nal := make([]byte, proto.VideoMTU+9)
	for _, id := range []uint16{65534, 65535, 0} {
		c.remember(id, nal, now)
	}
	missCachedRepair(t, &c, cachedRepairReq(65534, 2, 0, 0), now)
	wantCachedRepair(t, &c, cachedRepairReq(65535, 2, 0, 0), now, nal)
	wantCachedRepair(t, &c, cachedRepairReq(0, 2, 1, 1), now.Add(10*time.Millisecond), nal)
	now = now.Add(20 * time.Millisecond)
	c.remember(1, nal, now)
	c.remember(2, nal, now)
	c.reset()
	missCachedRepair(t, &c, cachedRepairReq(1, 2, 0, 1), now)
	missCachedRepair(t, &c, cachedRepairReq(2, 2, 0, 1), now)
	c.remember(1, nal, now)
	wantCachedRepair(t, &c, cachedRepairReq(1, 2, 0, 1), now, nal)
}

func TestVideoRepairCacheInvalidAndReusedIDs(t *testing.T) {
	var c videoRepairCache
	var now time.Time
	req := cachedRepairReq(42, 2, 0, 1)
	nal := make([]byte, proto.VideoMTU+2)
	c.remember(42, nal, now)
	c.remember(43, nal[:proto.VideoMTU], now)
	c.remember(44, nal[:proto.VideoMTU], now)
	missCachedRepair(t, &c, req, now) // single-packet frames still advance send order
	for _, size := range []int{0, 1, proto.VideoMTU, proto.MaxRepairFragments*proto.VideoMTU + 1} {
		c.remember(42, nal, now)
		c.remember(42, make([]byte, size), now)
		missCachedRepair(t, &c, req, now)
	}
	c.remember(42, nal, now)
	larger := make([]byte, 2*proto.VideoMTU+1)
	c.remember(42, larger, now)
	for _, bad := range []proto.VideoRepair{
		{}, req, cachedRepairReq(41, 3, 0, 1), cachedRepairReq(42, 1, 0, 0),
		cachedRepairReq(42, 3, 2, 1), cachedRepairReq(42, 3, 1, 3), cachedRepairReq(42, 257, 0, 256),
	} {
		missCachedRepair(t, &c, bad, now)
	}
	wantCachedRepair(t, &c, cachedRepairReq(42, 3, 0, 2), now, larger)
	missCachedRepair(t, &c, req, now.Add(10*time.Millisecond))
}

func TestVideoRepairCacheLifetime(t *testing.T) {
	var c videoRepairCache
	req := cachedRepairReq(1, 2, 1, 1)
	nal := make([]byte, proto.VideoMTU+1)
	now := time.Unix(100, 0)
	c.remember(1, nal, now)
	missCachedRepair(t, &c, req, now.Add(-time.Nanosecond))
	wantCachedRepair(t, &c, req, now.Add(40*time.Millisecond), nal)
	now = now.Add(time.Second)
	c.remember(1, nal, now)
	missCachedRepair(t, &c, req, now.Add(40*time.Millisecond+time.Nanosecond))
	missCachedRepair(t, &c, req, now.Add(20*time.Millisecond)) // clock rollback cannot revive an expired frame
}

func TestVideoRepairCacheSessionBudget(t *testing.T) {
	var c, other videoRepairCache
	var start time.Time // a real response at the zero time must still count
	nal := make([]byte, proto.VideoMTU+1)
	req := cachedRepairReq(1, 2, 0, 1)
	c.remember(1, nal, start)
	wantCachedRepair(t, &c, req, start, nal)
	c.reset()
	c.remember(1, nal, start)
	missCachedRepair(t, &c, req, start.Add(10*time.Millisecond-time.Nanosecond))
	wantCachedRepair(t, &c, req, start.Add(10*time.Millisecond), nal)
	for i := 2; i < 8; i++ {
		now := start.Add(time.Duration(i) * 20 * time.Millisecond)
		c.reset()
		c.remember(1, nal, now)
		wantCachedRepair(t, &c, req, now, nal)
	}

	c.reset()
	c.remember(1, nal, start)
	missCachedRepair(t, &c, req, start)
	now := start.Add(time.Second)
	c.remember(1, nal, now.Add(-time.Millisecond))
	missCachedRepair(t, &c, req, now.Add(-time.Nanosecond))
	other.remember(1, nal, now.Add(-time.Millisecond))
	wantCachedRepair(t, &other, req, now.Add(-time.Nanosecond), nal)
	wantCachedRepair(t, &c, req, now, nal)
	c.reset()
	c.remember(1, nal, now)
	wantCachedRepair(t, &c, req, now.Add(10*time.Millisecond), nal)
	c.remember(1, nal, now)
	missCachedRepair(t, &c, req, now.Add(20*time.Millisecond)) // rolling, not a fixed second
	wantCachedRepair(t, &c, req, now.Add(40*time.Millisecond), nal)
}

func TestVideoRepairCacheBoundedReuse(t *testing.T) {
	var c videoRepairCache
	var now time.Time
	const maxBytes = proto.MaxRepairFragments * proto.VideoMTU
	nal := make([]byte, maxBytes+1)
	for _, size := range []int{maxBytes * 3 / 4, maxBytes, maxBytes + 1} {
		c.remember(1, nal[:size], now)
		c.remember(2, nal[:size], now)
		if cap(c.frames[0].nal)+cap(c.frames[1].nal) > 2*maxBytes {
			t.Fatal("cache exceeded its capacity bound")
		}
	}
	id := uint16(0)
	if n := testing.AllocsPerRun(128, func() {
		id++
		c.remember(id, nal[:proto.VideoMTU+int(id)], now)
	}); n != 0 {
		t.Fatalf("warmed remember: %g allocations per frame", n)
	}
}

func TestVideoRepairCacheBusySlot(t *testing.T) {
	var now time.Time
	nal := bytes.Repeat([]byte{0x33}, proto.VideoMTU+1)
	for _, id := range []uint16{12, 11} {
		var c videoRepairCache
		c.remember(10, nal, now)
		c.remember(11, nal, now)

		// A preempted reader has pinned the oldest slot. The video producer
		// must neither wait for it nor overwrite it or lose an unrelated frame.
		c.reader.Lock()
		oldest := &c.frames[1]
		seq := oldest.ready.Swap(videoRepairBusy)
		c.remember(id, make([]byte, len(nal)), now)
		oldest.ready.Store(seq)
		c.reader.Unlock()
		if !bytes.Equal(oldest.nal, nal) {
			t.Fatal("overwrote a pinned slot")
		}
		missCachedRepair(t, &c, cachedRepairReq(10, 2, 0, 1), now)
		missCachedRepair(t, &c, cachedRepairReq(id, 2, 0, 1), now)
		if id != 11 {
			wantCachedRepair(t, &c, cachedRepairReq(11, 2, 0, 1), now, nal)
		}
	}
}

func TestVideoRepairCacheConcurrentReadersAndReset(t *testing.T) {
	var c videoRepairCache
	req := cachedRepairReq(9, 2, 0, 1)
	a := bytes.Repeat([]byte{0xaa}, 2*proto.VideoMTU)
	b := bytes.Repeat([]byte{0x55}, len(a))
	for i := range 64 {
		now := time.Unix(int64(i), 0)
		c.remember(9, a, now)
		start := make(chan struct{})
		var wg sync.WaitGroup
		var packets [4][2][]byte
		for j := range packets {
			wg.Go(func() {
				<-start
				packets[j][0], packets[j][1] = c.take(req, now)
			})
		}
		if i%2 == 1 {
			wg.Go(func() { <-start; c.remember(9, b, now) })
			wg.Go(func() { <-start; c.remember(9, a, now) })
			wg.Go(func() { <-start; c.reset() })
		}
		close(start)
		wg.Wait()
		hits := 0
		for _, p := range packets {
			if p[0] == nil && p[1] == nil {
				continue
			}
			hits++
			want := a
			if len(p[0]) > 10 && p[0][10] == b[0] {
				want = b
			}
			checkCachedRepairPacket(t, p[0], req, 0, want)
			checkCachedRepairPacket(t, p[1], req, 1, want)
		}
		if hits > 1 || i%2 == 0 && hits != 1 {
			t.Fatalf("round %d: %d successful readers", i, hits)
		}
	}
}
