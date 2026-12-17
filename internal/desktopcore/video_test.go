package desktopcore

import (
	"bytes"
	"testing"

	"opengv/internal/proto"
)

func frag(id, index, count uint16, data []byte) []byte {
	h := proto.VideoFragHdr{FrameID: id, FragIdx: index, FragCount: count, PayloadLen: uint16(len(data))}
	return append(h.Marshal(), data...)
}

func TestAssemblerRejectsMalformedWithoutChangingWindow(t *testing.T) {
	var a Assembler
	tail := frag(65535, 1, 2, []byte("b"))
	a.Push(tail)
	tail[len(tail)-1] = 0 // The socket buffer is reusable.
	for _, bad := range [][]byte{
		nil, frag(20, 0, 0, []byte("x")), frag(20, 0, MaxFragments+1, []byte("x")),
		frag(20, 1, 1, []byte("x")), frag(20, 0, 1, nil), frag(20, 0, 1, make([]byte, proto.VideoMTU+1)),
		frag(20, 0, 1, []byte("xy"))[:11], append(frag(20, 0, 1, []byte("x")), 0),
		frag(65535, 0, 1, []byte("wrong count")),
		frag(65535, 0, 3, []byte("c")),
	} {
		if u, drops, valid := a.Push(bad); valid || drops != 0 || u.Data != nil || a.pendingBytes != 1 {
			t.Fatal("malformed fragment disturbed assembly")
		}
	}
	a.Push(frag(65535, 1, 2, []byte("duplicate")))
	a.Push(frag(0, 0, 2, []byte("unfinished")))
	u, drops, valid := a.Push(frag(65535, 0, 2, []byte("a")))
	if !valid || drops != 0 || u.ID != 65535 || string(u.Data) != "ab" {
		t.Fatalf("reordered unit=%v, drops=%d, valid=%t", u, drops, valid)
	}
	if _, drops, _ := a.Push(frag(9, 0, 1, []byte("new"))); drops != 1 || a.pendingBytes != 0 {
		t.Fatal("window eviction did not release the incomplete frame")
	}
}

func TestAssemblerPendingByteBudgetAndRecovery(t *testing.T) {
	var a Assembler
	body := make([]byte, proto.VideoMTU)
	for i := uint16(0); i < MaxFragments-1; i++ {
		if u, n, ok := a.Push(frag(65535, i, MaxFragments, body)); !ok || n != 0 || u.Data != nil {
			t.Fatalf("unexpected result at %d", i)
		}
	}
	a.Push(frag(0, 0, 3, body))
	if a.pendingBytes != maxPendingBytes {
		t.Fatalf("at exact cap: %d bytes", a.pendingBytes)
	}
	old := frag(65534, 0, MaxFragments, []byte{1})
	if _, n, ok := a.Push(old); !ok || n != 1 || a.pendingBytes != maxPendingBytes || a.hasNewerComplete(65533) {
		t.Fatal("an older fragment displaced useful data or counted as a completed frame")
	}
	if _, n, ok := a.Push(frag(0, 1, 3, body)); !ok || n != 1 || a.pendingBytes != 2*len(body) {
		t.Fatal("pressure did not release oldest frame across wrap")
	}
	if u, n, ok := a.Push(frag(65535, MaxFragments-1, MaxFragments, body)); !ok || n != 0 || u.Data != nil || len(a.pending) != 1 {
		t.Fatal("late fragment revived displaced frame")
	}
	if u, n, ok := a.Push(frag(0, 2, 3, body)); !ok || n != 0 || u.ID != 0 || len(u.Data) != 3*len(body) || a.pendingBytes != 0 {
		t.Fatal("surviving frame failed to complete")
	}
}

func TestAssemblerCompletionAtByteLimit(t *testing.T) {
	var a Assembler
	body := make([]byte, proto.VideoMTU)
	for i := uint16(0); i < MaxFragments-1; i++ {
		a.Push(frag(65535, i, MaxFragments, body))
	}
	a.Push(frag(0, 1, 2, body))
	if a.pendingBytes != maxPendingBytes {
		t.Fatal("expected a full pending budget")
	}

	// Neither a whole packet nor the missing head of frame 0 needs to
	// stay pending. Both must leave the older reference intact.
	check := func(id uint16, packet, want []byte, pending int) {
		t.Helper()
		u, n, ok := a.Push(packet)
		clear(packet)
		if !ok || n != 0 || u.ID != id || !bytes.Equal(u.Data, want) || a.pendingBytes != pending {
			t.Fatalf("frame %d: valid=%t evicted=%d id=%d bytes=%d pending=%d, want pending=%d",
				id, ok, n, u.ID, len(u.Data), a.pendingBytes, pending)
		}
	}
	check(1, frag(1, 0, 1, []byte("single")), []byte("single"), maxPendingBytes)
	check(0, frag(0, 0, 2, []byte("head")), append([]byte("head"), body...), maxPendingBytes-len(body))
	u, n, ok := a.Push(frag(65535, MaxFragments-1, MaxFragments, body))
	if !ok || n != 0 || u.ID != 65535 || len(u.Data) != maxPendingBytes || a.pendingBytes != 0 {
		t.Fatal("the older frame could not finish")
	}
}

func BenchmarkAssemblerPush(b *testing.B) {
	for _, tc := range []struct {
		name  string
		count uint16
	}{{"single", 1}, {"fragmented", 8}} {
		b.Run(tc.name, func(b *testing.B) {
			var a Assembler
			h := proto.VideoFragHdr{FragCount: tc.count, PayloadLen: proto.VideoMTU}
			packet := make([]byte, 10+proto.VideoMTU)
			b.ReportAllocs()
			b.ResetTimer()
			for i := range b.N {
				h.FrameID = uint16(i)
				for idx := range tc.count {
					h.FragIdx = idx
					copy(packet, h.Marshal())
					u, _, ok := a.Push(packet)
					if !ok || (u.Data != nil) != (idx == tc.count-1) {
						b.Fatal("unexpected assembly result")
					}
				}
			}
		})
	}
}

func TestAssemblerMetadataWindowBound(t *testing.T) {
	var a Assembler
	for i := 0; i < 3*(frameWindow+1); i++ {
		_, drops, ok := a.Push(frag(uint16(65530+i), 0, MaxFragments, []byte("x")))
		want := min(i+1, frameWindow+1)
		if !ok || len(a.pending) != want || a.pendingBytes != want || (drops == 1) != (i > frameWindow) {
			t.Fatalf("window at %d: %d entries, %d bytes, %d evicted", i, len(a.pending), a.pendingBytes, drops)
		}
	}
}

func TestAssemblerDiscardBefore(t *testing.T) {
	var a Assembler
	push := func(id, idx, count uint16, data, want string) {
		t.Helper()
		u, n, valid := a.Push(frag(id, idx, count, []byte(data)))
		if !valid || n != 0 || string(u.Data) != want || want != "" && u.ID != id {
			t.Fatalf("id=%d valid=%t evicted=%d unit=%v", id, valid, n, u)
		}
	}
	push(65533, 0, 1, "done", "done")
	push(65535, 0, 2, "old", "")
	push(0, 1, 2, "ey", "")
	push(1, 1, 2, "b", "")
	a.DiscardBefore(0) // still incomplete
	if a.pendingBytes != 6 {
		t.Fatal("discarded before key completion")
	}
	push(0, 0, 2, "k", "key")
	a.DiscardBefore(0)
	a.DiscardBefore(0)
	push(65535, 1, 2, "late", "")
	push(65534, 0, 2, "unseen", "")
	push(65529, 0, 2, "window edge", "")
	if a.pendingBytes != 1 || len(a.pending) != 1 || !a.done[65533] || !a.done[0] ||
		a.done[65535] || len(a.done)+len(a.pending) > frameWindow+1 {
		t.Fatalf("pending=%d bytes=%d done=%v", len(a.pending), a.pendingBytes, a.done)
	}
	if _, n, valid := a.Push(frag(65535, 2, 2, []byte("bad"))); valid || n != 0 {
		t.Fatal("retirement hid malformed fragment header")
	}
	push(1, 0, 2, "a", "ab")
	push(9, 0, 2, "x", "")
	a.DiscardBefore(0) // replay after the entire older window expired
	if len(a.done) != 1 || a.pendingBytes != 1 {
		t.Fatalf("stale marks or lost successor: done=%v bytes=%d", a.done, a.pendingBytes)
	}
	push(9, 1, 2, "y", "xy")
}

func TestReceiverStillCountsSupersededPartial(t *testing.T) {
	var r Receiver
	q := make(chan AccessUnit, 1)
	r.Push(frag(101, 0, 2, []byte{1}), q)
	r.Push(frag(102, 0, 1, []byte{0, 0, 1, 0x65}), q)
	v, c, e, d := r.Push(frag(110, 0, 2, []byte{2}), q)
	if !v || c || e != 1 || d != 0 || r.TakePressureDrops() != 0 || len(q) != 1 || (<-q).ID != 102 {
		t.Fatalf("valid=%t completed=%t evicted=%d dropped=%d", v, c, e, d)
	}
}

func TestOrderRecoveryAndEpoch(t *testing.T) {
	var o Order
	check := func(id uint16, key, wantDecode, wantRequest bool, wantLast uint16) {
		t.Helper()
		if decode, request := o.Accept(id, key); decode != wantDecode || request != wantRequest || o.Last() != wantLast {
			t.Fatalf("frame=%d decode=%t request=%t last=%d", id, decode, request, o.Last())
		}
	}
	check(65534, false, false, true, 65534)
	check(65535, true, true, false, 65535)
	check(0, false, true, false, 0)
	check(2, false, false, true, 2)
	check(1, true, false, false, 2)
	check(3, true, true, false, 3)
	o.Lost()
	check(3, true, false, false, 3)
	check(4, false, false, true, 4)
	check(5, true, true, false, 5)
	o.BeginAt(0)
	check(65535, true, false, false, 65535)
	check(0, false, false, true, 0)
	check(1, true, true, false, 1)
	check(32769, true, false, false, 1) // ambiguous half-range
	check(32768, true, true, false, 32768)
}

func TestReceiverFragmentAndQueueAccounting(t *testing.T) {
	var r Receiver
	queue := make(chan AccessUnit, 1)
	check := func(packet []byte, valid, completed bool, evicted, dropped uint64) {
		t.Helper()
		v, c, e, d := r.Push(packet, queue)
		if v != valid || c != completed || e != evicted || d != dropped {
			t.Fatalf("valid=%t completed=%t evicted=%d dropped=%d; want %t %t %d %d", v, c, e, d, valid, completed, evicted, dropped)
		}
	}
	check(nil, false, false, 0, 0)
	check(frag(65535, 0, 2, []byte("old")), true, false, 0, 0)
	check(frag(0, 0, 1, []byte("first")), true, true, 0, 0)
	check(frag(0, 0, 1, []byte("duplicate")), true, false, 0, 0)
	tail := frag(8, 1, 2, []byte("b"))
	check(tail, true, false, 1, 0) // Only the partial frame was evicted.
	clear(tail)
	check(frag(8, 0, 3, []byte("wrong count")), false, false, 0, 0)
	check(frag(65535, 1, 2, []byte("late")), true, false, 0, 0)
	check(frag(8, 0, 2, []byte("a")), true, true, 0, 1)
	if len(queue) != 1 {
		t.Fatal("missing replacement unit")
	}
	if u := <-queue; u.ID != 8 || string(u.Data) != "ab" {
		t.Fatalf("unit = %+v", u)
	}
}

func TestReceiverPrioritizesOnlyFreshKeys(t *testing.T) {
	idr := []byte{0, 0, 0, 1, 0x65}
	for _, tc := range []struct {
		name string
		data []byte
		key  bool
	}{
		{"AVC", idr, true},
		{"HEVC", proto.PackVideo(proto.HEVC, true, []byte{1}), true},
		{"AV1", proto.PackVideo(proto.AV1, true, []byte{2}), true},
		{"tag overrides body", proto.PackVideo(proto.AV1, false, idr), false},
		{"invalid tag", proto.PackVideo(3, true, idr), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var r Receiver
			queue := make(chan AccessUnit, 3)
			push := func(id uint16, body []byte, wantDrops uint64) {
				t.Helper()
				v, c, e, d := r.Push(frag(id, 0, 1, body), queue)
				if !v || !c || e != 0 || d != wantDrops {
					t.Fatalf("frame %d: valid=%t completed=%t evicted=%d dropped=%d, want %d drops", id, v, c, e, d, wantDrops)
				}
			}
			push(65534, []byte{1}, 0)
			push(0, []byte{2}, 0)
			push(65535, idr, 0) // Late IDR must not flush frame 0.
			if tc.key {
				push(1, tc.data, 3)
			} else {
				push(1, tc.data, 1)
				if len(queue) != 3 || (<-queue).ID != 0 || (<-queue).ID != 65535 {
					t.Fatal("overflow did not retain queued units in arrival order")
				}
			}
			if len(queue) != 1 {
				t.Fatalf("remaining queue length = %d", len(queue))
			}
			if u := <-queue; u.ID != 1 || !bytes.Equal(u.Data, tc.data) {
				t.Fatalf("unit = %+v, want original payload %x", u, tc.data)
			}
		})
	}
}

func TestReceiverFullQueueLateCompletion(t *testing.T) {
	idr := []byte{0, 0, 1, 0x65}
	for _, size := range []int{1, 3} {
		var r Receiver
		queue := make(chan AccessUnit, size)
		r.Push(frag(65535, 0, 2, idr[:2]), queue)
		r.Push(frag(0, 0, 1, idr), queue)
		for i := 1; i < size; i++ {
			r.Push(frag(uint16(i), 0, 1, []byte{0, 0, 1, 0x41}), queue)
		}
		// The desktop stops changing here. There may be no next keyframe.
		v, c, e, d := r.Push(frag(65535, 1, 2, idr[2:]), queue)
		if !v || !c || e != 0 || d != 1 || len(queue) != size {
			t.Fatalf("size %d: valid=%t complete=%t evicted=%d dropped=%d queued=%d", size, v, c, e, d, len(queue))
		}
		for i := range size {
			if u := <-queue; u.ID != uint16(i) {
				t.Errorf("size %d: queued frame %d, want %d", size, u.ID, i)
			}
		}
	}
}

func TestReceiverLateCompletionAfterRecovery(t *testing.T) {
	idr := []byte{0, 0, 1, 0x65}
	delta := []byte{0, 0, 1, 0x41}
	for _, old := range [][]byte{delta, idr} {
		var r Receiver
		queue := make(chan AccessUnit, 3)
		// The old frame finishes while there is still room. It must not
		// consume the slot needed for the last dependent of the new IDR.
		r.Push(frag(65535, 1, 2, old[2:]), queue)
		r.Push(frag(0, 0, 1, idr), queue)
		head := frag(65535, 0, 2, old[:2])
		for i, wantDrops := range []uint64{1, 0} {
			v, c, e, d := r.Push(head, queue)
			if !v || c != (i == 0) || e != 0 || d != wantDrops {
				t.Errorf("old %x, copy %d: valid=%t complete=%t evicted=%d dropped=%d", old, i, v, c, e, d)
			}
		}
		for _, id := range []uint16{1, 2} {
			if _, c, e, d := r.Push(frag(id, 0, 1, delta), queue); !c || e != 0 || d != 0 {
				t.Errorf("frame %d: complete=%t evicted=%d dropped=%d", id, c, e, d)
			}
		}
		var order Order
		for id := range uint16(3) {
			if len(queue) == 0 {
				t.Fatalf("missing frame %d", id)
			}
			u := <-queue
			_, key, _ := proto.UnpackVideo(u.Data)
			if decode, request := order.Accept(u.ID, key); u.ID != id || !decode || request {
				t.Fatalf("want decodable frame %d, got %d: decode=%t request=%t", id, u.ID, decode, request)
			}
		}
	}
}

func TestReceiverOvertakenReferenceAcrossWrap(t *testing.T) {
	for _, ref := range [][]byte{{0, 0, 1, 0x41}, {0, 0, 1, 0x65}, proto.PackVideo(proto.HEVC, true, []byte{1})} {
		var r Receiver
		var order Order
		queue := make(chan AccessUnit, 3)
		codec, key, _ := proto.UnpackVideo(ref)
		delta := proto.PackVideo(codec, false, []byte{0, 0, 1, 0x41})
		if !key {
			order.Accept(65534, true)
		}
		r.Push(frag(65535, 0, 2, ref[:2]), queue)
		next := frag(0, 0, 1, delta)
		for i := range 2 {
			if v, c, e, d := r.Push(next, queue); !v || c != (i == 0) || e != 0 || d != 0 {
				t.Fatalf("successor copy %d: valid=%t complete=%t evicted=%d dropped=%d", i, v, c, e, d)
			}
		}
		clear(next)
		if v, c, e, d := r.Push(frag(65535, 1, 2, ref[2:]), queue); !v || !c || e != 0 || d != 0 || len(queue) != 2 {
			t.Fatalf("reference %x: valid=%t complete=%t evicted=%d dropped=%d queued=%d", ref, v, c, e, d, len(queue))
		}
		for i, want := range [][]byte{ref, delta} {
			u := <-queue
			_, key, _ := proto.UnpackVideo(u.Data)
			if decode, request := order.Accept(u.ID, key); !decode || request || u.ID != uint16(65535+i) || !bytes.Equal(u.Data, want) {
				t.Fatalf("reference %x: got %d (%x) decode=%t request=%t", ref, u.ID, u.Data, decode, request)
			}
		}
		var refresh IdleRefresh
		if refresh.Due(&r, false) || refresh.Due(&r, false) {
			t.Fatal("a repaired chain still triggered a refresh")
		}
	}
}

func TestPushAsOvertakenKeyBeforePartialTail(t *testing.T) {
	key := proto.PackVideo(proto.AV1, true, []byte{1})
	delta := proto.PackVideo(proto.AV1, false, []byte{2})
	for _, backlog := range []int{2, 3} {
		var r Receiver
		queue := make(chan uint16, 3)
		push := func(id, idx, count uint16, data []byte, wantDrops uint64) {
			t.Helper()
			v, _, e, d := PushAs(&r, frag(id, idx, count, data), queue, func(u AccessUnit) uint16 { return u.ID })
			if !v || e != 0 || d != wantDrops {
				t.Fatalf("backlog %d, frame %d: valid=%t evicted=%d dropped=%d, want %d drops", backlog, id, v, e, d, wantDrops)
			}
		}
		for i := range backlog {
			push(uint16(65535-backlog+i), 0, 1, delta, 0)
		}
		push(65535, 0, 2, key[:3], 0)
		push(1, 0, 2, delta[:3], 0)
		var refresh IdleRefresh
		if refresh.Due(&r, false) {
			t.Fatal("missing reorder grace")
		}
		// Charge only the held unit's slot now. The key frees the rest.
		push(0, 0, 1, delta, uint64(backlog-2))
		push(65535, 1, 2, key[3:], 2)
		if !refresh.Due(&r, false) {
			t.Fatal("repair hid the newer incomplete tail")
		}
		push(1, 1, 2, delta[3:], 0)
		if len(queue) != 3 || <-queue != 65535 || <-queue != 0 || <-queue != 1 {
			t.Fatal("the recovered key and both dependents should be queued in order")
		}
	}
}

func TestReceiverMissingReferenceRecovery(t *testing.T) {
	delta := []byte{0, 0, 1, 0x41}
	idr := []byte{0, 0, 1, 0x65}
	for _, mode := range []string{"new key", "next dependent", "window eviction"} {
		t.Run(mode, func(t *testing.T) {
			var r Receiver
			queue := make(chan AccessUnit, 3)
			r.Push(frag(65535, 0, 2, delta[:2]), queue)
			r.Push(frag(0, 0, 1, delta), queue)
			var refresh IdleRefresh
			if len(queue) != 0 || refresh.Due(&r, false) || !refresh.Due(&r, false) {
				t.Fatal("an idle, blocked tail must still trigger bounded recovery")
			}
			switch mode {
			case "new key":
				_, c, e, d := r.Push(frag(1, 0, 1, idr), queue)
				if !c || e != 0 || d != 1 || len(queue) != 1 || (<-queue).ID != 1 {
					t.Fatal("key must replace the held unit exactly once")
				}
			case "next dependent":
				_, c, e, d := r.Push(frag(1, 0, 1, delta), queue)
				if !c || e != 0 || d != 0 || len(queue) != 2 || (<-queue).ID != 0 || (<-queue).ID != 1 {
					t.Fatal("a true gap must reach Order, not grow the hold")
				}
			case "window eviction":
				_, c, e, d := r.Push(frag(frameWindow, 0, 2, idr[:2]), queue)
				if c || e != 1 || d != 0 || len(queue) != 1 || (<-queue).ID != 0 {
					t.Fatal("evicting the reference must release the dependent without recounting it")
				}
			}
		})
	}
}

func TestReceiverLatestCompleteKeyBeforePartial(t *testing.T) {
	var r Receiver
	queue := make(chan AccessUnit, 3)
	for i := range cap(queue) {
		r.Push(frag(uint16(65532+i), 0, 1, []byte{0, 0, 1, 0x41}), queue)
	}
	r.Push(frag(0, 0, 2, []byte{0, 0}), queue)
	_, c, e, d := r.Push(frag(65535, 0, 1, []byte{0, 0, 1, 0x65}), queue)
	// Merely making one slot would leave two broken dependents ahead of
	// the IDR, causing Order to ask for a keyframe already in the queue.
	var order Order
	order.Accept(65531, true)
	requests := 0
	for len(queue) > 0 {
		u := <-queue
		_, key, _ := proto.UnpackVideo(u.Data)
		if _, request := order.Accept(u.ID, key); request {
			requests++
		}
	}
	if !c || e != 0 || d != 3 || order.Last() != 65535 || requests != 0 {
		t.Fatalf("complete=%t evicted=%d dropped=%d last=%d requests=%d", c, e, d, order.Last(), requests)
	}
	var refresh IdleRefresh
	if refresh.Due(&r, false) || !refresh.Due(&r, false) {
		t.Fatal("the incomplete successor no longer triggers idle recovery")
	}
	_, c, e, d = r.Push(frag(0, 1, 2, []byte{1, 0x41}), queue)
	if !c || e != 0 || d != 0 || len(queue) != 1 {
		t.Fatal("keyframe replacement discarded the partial successor")
	}
	if decode, request := order.Accept((<-queue).ID, false); !decode || request {
		t.Fatal("the wrapped successor lost its reference")
	}
}

func TestReceiverConcurrentReader(t *testing.T) {
	const frames = 1024
	queue := make(chan AccessUnit, 3)
	done := make(chan uint64, 1)
	go func() {
		var r Receiver
		var dropped uint64
		for i := range frames {
			nal := byte(0x41)
			if i%13 == 0 {
				nal = 0x65
			}
			_, _, _, n := r.Push(frag(uint16(65530+i), 0, 1, []byte{0, 0, 1, nal}), queue)
			dropped += n
		}
		close(queue)
		done <- dropped
	}()
	var read uint64
	var last uint16
	for u := range queue {
		if read != 0 && int16(u.ID-last) <= 0 {
			t.Errorf("frame %d followed %d", u.ID, last)
		}
		last = u.ID
		read++
	}
	if dropped := <-done; read+dropped != frames || last != (65530+frames-1)%65536 {
		t.Fatalf("read=%d dropped=%d last=%d", read, dropped, last)
	}
}

func TestReceiverConcurrentReorderedBursts(t *testing.T) {
	const bursts = 256
	keyID := func(i int) uint16 { return uint16(65534 + 4*i) }
	var r Receiver
	queue := make(chan AccessUnit, 3)
	var completed, dropped uint64
	go func() {
		defer close(queue)
		idr := []byte{0, 0, 1, 0x65}
		delta := []byte{0, 0, 1, 0x41}
		for i := range bursts {
			id := keyID(i)
			old := frag(id-1, 1, 2, delta[2:])
			for _, packet := range [][]byte{
				frag(id-1, 0, 2, delta[:2]), frag(id, 0, 1, idr),
				frag(id+1, 0, 2, delta[:2]), frag(id+2, 0, 1, delta),
				old, old, // Neither a superseded unit nor its duplicate releases the hold.
				frag(id+1, 1, 2, delta[2:]),
			} {
				v, c, e, d := r.Push(packet, queue)
				if !v || e != 0 {
					t.Errorf("burst %d: valid=%t evicted=%d", i, v, e)
				}
				if c {
					completed++
				}
				dropped += d
			}
		}
	}()
	var read uint64
	var order Order
	var intact bool
	for u := range queue {
		if (u.ID-keyID(0))%4 == 3 || read > 0 && int16(u.ID-order.Last()) <= 0 {
			t.Errorf("superseded or reordered frame %d after %d", u.ID, order.Last())
		}
		// The reader may win a suffix while the next key flushes an
		// older burst's prefix. Only intact chains should reach decode.
		_, key, _ := proto.UnpackVideo(u.Data)
		intact = key || intact && u.ID == order.Last()+1
		if decode, request := order.Accept(u.ID, key); decode != intact || request == intact {
			t.Errorf("frame %d: intact=%t decode=%t request=%t", u.ID, intact, decode, request)
		}
		read++
	}
	if completed != 4*bursts || read+dropped != completed || !intact || order.Last() != keyID(bursts-1)+2 {
		t.Fatalf("completed=%d read=%d dropped=%d last=%d", completed, read, dropped, order.Last())
	}
}

func TestIdleRefreshIncompleteTail(t *testing.T) {
	var r Receiver
	var refresh IdleRefresh
	queue := make(chan AccessUnit, 3)
	check := func(want bool) {
		t.Helper()
		if got := refresh.Due(&r, false); got != want {
			t.Fatalf("refresh=%v want %v; tail=%v", got, want, r.tail.Load())
		}
	}
	check(false)
	r.Push(frag(65535, 0, 2, []byte("a")), queue)
	check(false) // give legitimate reordering one whole tick
	r.Push(frag(0, 0, 2, []byte("b")), queue)
	check(false) // newer frame across wrap
	r.Push(frag(65535, 1, 2, []byte("c")), queue)
	r.Push(frag(1, 0, 0, []byte("bad")), queue)
	check(true) // neither the delayed older frame nor a bad packet masks the tail
	check(true)
	check(true)
	check(false) // no endless refresh loop
	r.Push(frag(0, 1, 2, []byte("d")), queue)
	check(false)
	r.Push(frag(1, 0, 2, []byte("e")), queue)
	check(false)
	r.Push(frag(2, 0, 1, []byte("f")), queue)
	check(false)
	check(false) // full successor supersedes the unfinished frame
	if refresh.Due(&r, true) {
		t.Fatal("reassembly alone reset the budget")
	}
	refresh = IdleRefresh{} // decoder output, not just a completed packet
	if !refresh.Due(&r, true) {
		t.Fatal("missing decoder output did not request a picture")
	}
}

func TestIdleRefreshWrapWithStalePackets(t *testing.T) {
	var r Receiver
	var refresh IdleRefresh
	queue := make(chan AccessUnit, 1)
	r.Push(frag(65535, 0, 2, []byte("a")), queue)
	if refresh.Due(&r, false) {
		t.Fatal("missing reorder grace")
	}
	// The exact half-range is ambiguous, not a forward jump. Neither it
	// nor a frame just outside the receive window may hide the missing tail.
	for _, id := range []uint16{32767, 65535 - frameWindow - 1} {
		v, c, e, d := r.Push(frag(id, 0, 1, []byte("stale")), queue)
		if !v || c || e != 0 || d != 0 {
			t.Fatalf("stale frame %d disturbed the receive window", id)
		}
	}
	if !refresh.Due(&r, false) {
		t.Fatal("frame 65535 was mistaken for a complete tail")
	}
}

func TestIdleRefreshBudgetWithoutOutput(t *testing.T) {
	for _, mode := range []string{"incomplete replies", "buffered replies"} {
		t.Run(mode, func(t *testing.T) {
			var r Receiver
			var refresh IdleRefresh
			queue := make(chan AccessUnit, 1)
			// A picture was shown, then the final update lost a fragment.
			r.Push(frag(65535, 0, 2, []byte("a")), queue)
			if refresh.Due(&r, false) || !refresh.Due(&r, false) {
				t.Fatal("expected one tick of reorder grace before the first request")
			}
			requests := 1
			for id := range uint16(6) {
				count := uint16(2)
				if mode == "buffered replies" {
					count = 1
				}
				// No decoder output, even when the IDR arrived in full.
				r.Push(frag(id, 0, count, []byte{0, 0, 1, 0x65}), queue)
				for range 2 {
					if refresh.Due(&r, false) {
						requests++
					}
				}
			}
			if requests != 3 || refresh.Due(&r, true) {
				t.Fatalf("got %d requests without output, want exactly 3 and no further retry", requests)
			}
		})
	}
}
