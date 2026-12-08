package desktopcore

import (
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
