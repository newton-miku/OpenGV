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
