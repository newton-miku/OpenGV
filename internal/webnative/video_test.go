package webnative

import (
	"bytes"
	"testing"
	"time"

	"opengv/internal/proto"
)

// Synthetic NALs exercise packaging, not a desktop or a decoder.
var (
	testAVCC = []byte{1, 66, 0, 31, 0xff, 0xe1, 0, 4, 0x67, 66, 0, 31, 1, 0, 2, 0x68, 0xce}
	testSPS  = []byte{0, 0, 0, 1, 0x67, 66, 0, 31}
	testPPS  = []byte{0, 0, 0, 1, 0x68, 0xce}
	testIDR  = []byte{0, 0, 1, 0x65, 0x80}
)

func join(parts ...[]byte) []byte { return bytes.Join(parts, nil) }

func datagram(id, idx, count uint16, payload []byte) []byte {
	h := proto.VideoFragHdr{FrameID: id, FragIdx: idx, FragCount: count, PayloadLen: uint16(len(payload))}
	return append(h.Marshal(), payload...)
}

func TestSelfContainedKeyframes(t *testing.T) {
	var p parameterSets
	if _, _, ok := p.prepare(testIDR); ok {
		t.Fatal("forwarded IDR without configuration")
	}
	for _, cfg := range [][]byte{testAVCC, join(testSPS, testPPS)} {
		if !p.configure(cfg) {
			t.Fatal("expected valid configuration")
		}
		if data, key, ok := p.prepare(testIDR); !ok || !key || !bytes.Equal(data, join(testSPS, testPPS, testIDR)) {
			t.Fatalf("IDR packaging: key=%v ok=%v data=%x", key, ok, data)
		}
		full := join(testSPS, testPPS, testIDR)
		if data, key, ok := p.prepare(full); !ok || !key || !bytes.Equal(data, full) {
			t.Fatal("in-band access unit changed")
		}
		inter := []byte{0, 0, 0, 1, 0x41, 0x82}
		if data, key, ok := p.prepare(inter); !ok || key || !bytes.Equal(data, inter) {
			t.Fatal("incorrect delta classification")
		}
	}
	var inBand parameterSets
	if data, key, ok := inBand.prepare(join(testSPS, testPPS)); !ok || key || len(data) != 0 {
		t.Fatal("configuration leaked as a picture")
	}
	if data, key, ok := inBand.prepare(testIDR); !ok || !key || !bytes.Equal(data, join(testSPS, testPPS, testIDR)) {
		t.Fatal("separate in-band configuration ignored")
	}
	old := join(inBand.sps, inBand.pps)
	for _, bad := range [][]byte{testAVCC[:7], testAVCC[:len(testAVCC)-1], {1, 2, 3}, {0, 0, 1, 0xe7, 0x80}, bytes.Repeat([]byte{1}, maxConfigBytes+1)} {
		if inBand.configure(bad) || !bytes.Equal(join(inBand.sps, inBand.pps), old) {
			t.Fatal("invalid metadata replaced valid configuration")
		}
	}
	for _, bad := range [][]byte{{1, 7}, {0, 0, 1}, {0, 0, 1, 0xe5, 1}, {0, 0, 1, 0x79, 1}, join(testIDR, testSPS), join(testIDR, []byte{0, 0, 1, 0x41, 1})} {
		if _, _, ok := inBand.prepare(bad); ok {
			t.Fatalf("accepted invalid AU %x", bad)
		}
	}
}

type sample struct {
	key  bool
	data []byte
}

func TestReorderWrapAndRecover(t *testing.T) {
	var q videoQueue
	var codec parameterSets
	if !codec.configure(testAVCC) {
		t.Fatal("bad fixture")
	}
	now := time.Unix(100, 0)
	var samples []sample
	emit := func(k bool, au []byte) error { samples = append(samples, sample{k, au}); return nil }
	flush := func() {
		t.Helper()
		if err := q.flush(now, &codec, emit); err != nil {
			t.Fatal(err)
		}
	}
	inter := func(seq byte) []byte { return []byte{0, 0, 1, 0x41, seq} }
	pkt := func(id uint16, data []byte) { q.push(datagram(id, 0, 1, data), now); flush() }
	// A complete future inter picture arrives before the first IDR; the IDR
	// itself fragments in reverse order with a duplicate at the wrap boundary.
	pkt(0, inter(1))
	q.push(datagram(65535, 1, 2, testIDR[3:]), now)
	q.push(datagram(65535, 1, 2, testIDR[3:]), now)
	flush()
	if len(samples) != 0 {
		t.Fatal("emitted before complete key")
	}
	q.push(datagram(65535, 0, 2, testIDR[:3]), now)
	flush()
	pkt(2, inter(3))
	pkt(1, inter(2))
	pkt(65535, testIDR)
	if len(samples) != 4 || !samples[0].key || !bytes.Equal(samples[0].data, join(testSPS, testPPS, testIDR)) {
		t.Fatalf("earlier IDR or wrap lost: %#v", samples)
	}
	for i := 1; i < 4; i++ {
		if samples[i].key || !bytes.Equal(samples[i].data, inter(byte(i))) {
			t.Fatalf("delta out of sequence at %d", i)
		}
	}
	// Frame 3 never finishes. Inter pictures cannot cross the loss, and a
	// delayed frame 3 (even a key) cannot rewind a later recovery key.
	q.push(datagram(3, 1, 2, []byte{0x41, 4}), now)
	pkt(4, inter(5))
	now = now.Add(reorderDelay + time.Millisecond)
	flush()
	if q.decodable || len(samples) != 4 {
		t.Fatal("inter picture crossed a loss")
	}
	pkt(5, testIDR)
	pkt(3, testIDR)
	pkt(6, inter(7))
	if len(samples) != 6 || !samples[4].key || samples[5].key || !bytes.Equal(samples[5].data, inter(7)) || q.bytes != 0 {
		t.Fatal("failed ordered recovery")
	}
}

func TestMissingFrameAndConflictingFragments(t *testing.T) {
	var q videoQueue
	var p parameterSets
	p.configure(testAVCC)
	now := time.Unix(100, 0)
	var got []bool
	emit := func(key bool, _ []byte) error { got = append(got, key); return nil }
	put := func(id, idx, count uint16, data []byte) {
		q.push(datagram(id, idx, count, data), now)
		if err := q.flush(now, &p, emit); err != nil {
			t.Fatal(err)
		}
	}
	put(42, 0, 1, testIDR)
	put(44, 0, 1, []byte{0, 0, 1, 0x41, 1})
	now = now.Add(reorderDelay)
	put(45, 0, 1, testIDR)
	put(46, 0, 2, testIDR[:3])
	put(46, 0, 2, []byte{0, 1, 1})
	put(46, 1, 2, testIDR[3:])
	put(47, 0, 1, []byte{0, 0, 1, 0x41, 1})
	put(48, 0, 1, testIDR)
	if len(got) != 3 || !got[0] || !got[1] || !got[2] {
		t.Fatalf("emitted corrupt deltas %v", got)
	}
}

func TestFragmentLimits(t *testing.T) {
	var q videoQueue
	now := time.Unix(100, 0)
	for _, pkt := range [][]byte{nil, {0, 0, 0}, datagram(1, 0, 0, []byte{1}), datagram(1, 2, 2, []byte{1}), datagram(1, 0, maxFragments+1, []byte{1}), datagram(1, 0, 1, nil), datagram(1, 0, 1, make([]byte, proto.VideoMTU+1)), append(datagram(1, 0, 1, []byte{1}), 2)} {
		q.push(pkt, now)
		if q.started || q.bytes != 0 {
			t.Fatal("reserved storage for invalid header")
		}
	}
	big := make([]byte, proto.VideoMTU)
	big[0] = 1
	for id := uint16(0); id < frameWindow+4; id++ {
		for frag := uint16(0); frag < maxFragments-1; frag++ {
			q.push(datagram(id, frag, maxFragments, big), now)
			if q.bytes > maxPendingBytes || len(q.frames) > frameWindow {
				t.Fatal("unbounded pending storage")
			}
		}
	}
	var p parameterSets
	if err := q.flush(now.Add(maxAssemblyTime), &p, func(bool, []byte) error { t.Fatal("forwarded partial frame"); return nil }); err != nil {
		t.Fatal(err)
	}
	if len(q.frames) != 0 || q.bytes != 0 {
		t.Fatalf("expired fragments retained: %d bytes", q.bytes)
	}
}

func TestBlockedQueueRestartsAtSelfContainedIDR(t *testing.T) {
	now := time.Unix(100, 0)
	full := join(testSPS, testPPS, testIDR)
	delta := []byte{0, 0, 1, 0x41, 1}
	for _, mode := range []string{"missing", "partial", "startup"} {
		t.Run(mode, func(t *testing.T) {
			var q videoQueue
			var p parameterSets
			var got []sample
			put := func(id, count uint16, b []byte) {
				q.push(datagram(id, 0, count, b), now)
				if err := q.flush(now, &p, func(k bool, d []byte) error { got = append(got, sample{k, d}); return nil }); err != nil {
					t.Fatal(err)
				}
			}
			if mode != "startup" {
				put(65534, 1, full)
				got = nil
			}
			switch mode {
			case "partial":
				put(65535, 2, delta)
			case "startup":
				put(65535, 1, delta)
			}
			put(1, 1, delta)
			put(0, 1, full)
			if len(got) != 2 {
				t.Fatalf("still blocked before late packet: %d frames", len(got))
			}
			put(65535, 1, full)
			if len(got) != 2 || !got[0].key || !bytes.Equal(got[0].data, full) || got[1].key || !bytes.Equal(got[1].data, delta) || q.bytes != 0 || q.next != 2 {
				t.Fatalf("output=%v pending=%d next=%d", got, q.bytes, q.next)
			}
		})
	}
}

func TestBlockedQueuePreservesReordering(t *testing.T) {
	now := time.Unix(100, 0)
	delta := []byte{0, 0, 1, 0x41, 1}
	for _, candidate := range [][]byte{delta, testIDR, join(testSPS, testIDR), join(testSPS, testPPS, testIDR, delta)} {
		var q videoQueue
		var p parameterSets
		p.configure(testAVCC)
		q.push(datagram(10, 0, 1, testIDR), now)
		flush := func() {
			if err := q.flush(now, &p, func(bool, []byte) error { return nil }); err != nil {
				t.Fatal(err)
			}
		}
		flush()
		q.push(datagram(12, 0, 1, candidate), now)
		flush()
		if q.next != 11 || q.bytes != len(candidate) || !q.decodable {
			t.Fatalf("skipped gap for %x", candidate)
		}
	}
}
