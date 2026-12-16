package desktopcore

import (
	"bytes"
	"testing"

	"opengv/internal/proto"
)

func checkRepairChain(t *testing.T, q chan AccessUnit, first uint16, frames ...[]byte) {
	t.Helper()
	if len(q) != len(frames) {
		t.Fatalf("queued %d units, want %d", len(q), len(frames))
	}
	var order Order
	for i, data := range frames {
		u := <-q
		_, key, _ := proto.UnpackVideo(u.Data)
		decode, request := order.Accept(u.ID, key)
		if u.ID != first+uint16(i) || !bytes.Equal(u.Data, data) || !decode || request {
			t.Fatalf("want decodable frame %d, got %d (%d bytes), decode=%t request=%t", first+uint16(i), u.ID, len(u.Data), decode, request)
		}
	}
}

func TestMissingReferencePushAs(t *testing.T) {
	for _, tc := range []struct {
		name            string
		id, first, last uint16
	}{
		{"middle", 42, 3, 3},
		{"two nonadjacent across wrap", 65535, 1, 5},
		{"first fragment of frame zero", 0, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var r Receiver
			q := make(chan AccessUnit, 3)
			var requests []proto.VideoRepair
			push := func(packet []byte, complete bool) {
				t.Helper()
				before := r.ReferenceWaitStart()
				v, c, e, d := PushAs(&r, packet, q, func(u AccessUnit) AccessUnit { return u })
				if !v || c != complete || e+d != 0 {
					t.Fatalf("valid=%t completed=%t evicted=%d dropped=%d", v, c, e, d)
				}
				// The producer, not the snapshot, detects a new hold.
				if start := r.ReferenceWaitStart(); start != before && !start.IsZero() {
					if req, ok := r.MissingReference(); ok {
						requests = append(requests, req)
					}
				}
			}
			key := proto.PackVideo(proto.HEVC, true, []byte{1})
			ref := proto.PackVideo(proto.HEVC, false, []byte{2, 3})
			next := proto.PackVideo(proto.HEVC, false, []byte{4})
			count := uint16(len(ref))
			part := func(i uint16) []byte { return frag(tc.id, i, count, ref[i:i+1]) }
			push(frag(tc.id-1, 0, 1, key), true)
			for i := count; i > 0; {
				i--
				if i != tc.first && i != tc.last {
					push(part(i), false)
				}
			}
			push(frag(tc.id+1, 1, 2, next[3:]), false)
			if _, ok := r.MissingReference(); ok {
				t.Fatal("an incomplete successor is not evidence of a gap")
			}
			head := frag(tc.id+1, 0, 2, next[:3])
			push(head, true)
			start := r.ReferenceWaitStart()
			want := proto.VideoRepair{FrameID: tc.id, FragCount: count, First: tc.first, Last: tc.last}
			if len(requests) != 1 || requests[0] != want {
				t.Fatalf("requests=%+v, want only %+v", requests, want)
			}
			if n := testing.AllocsPerRun(100, func() {
				if got, ok := r.MissingReference(); !ok || got != want {
					t.Fatalf("snapshot changed: %+v, %t", got, ok)
				}
			}); n != 0 {
				t.Fatalf("snapshot allocated %v times", n)
			}
			// Replay exactly the requested indices, last first. Duplicates
			// can race either the repair or the original transmissions.
			req := requests[0]
			push(head, false)
			if req.First != req.Last {
				push(part(req.Last), false)
				push(part(req.Last), false)
			}
			if len(q) != 1 || r.ReferenceWaitStart() != start {
				t.Fatal("duplicate or partial repair released the hold or moved its deadline")
			}
			push(part(req.First), true)
			push(part(req.First), false)
			push(head, false)
			if _, ok := r.MissingReference(); ok || len(requests) != 1 || !r.ReferenceWaitStart().IsZero() || r.tail.Load() != 0 {
				t.Fatal("repaired pair still waiting or requested twice")
			}
			checkRepairChain(t, q, tc.id-1, key, ref, next)
		})
	}
}

func TestMissingReferenceFragmentLimits(t *testing.T) {
	for _, tc := range []struct {
		name           string
		count, missing uint16
		want           bool
	}{
		{"minimum", 2, 1, true},
		{"maximum", proto.MaxRepairFragments, 2, true},
		{"oversized", proto.MaxRepairFragments + 1, 1, false},
		{"three missing", 5, 3, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var r Receiver
			q := make(chan AccessUnit, 2)
			key := []byte{0, 0, 1, 0x65}
			next := []byte{0, 0, 1, 0x41}
			first := tc.count - tc.missing
			r.Push(frag(10, 0, tc.count, key), q)
			for i := uint16(1); i < first; i++ {
				r.Push(frag(10, i, tc.count, []byte{1}), q)
			}
			r.Push(frag(11, 0, 1, next), q)
			start := r.ReferenceWaitStart()
			got, ok := r.MissingReference()
			want := proto.VideoRepair{FrameID: 10, FragCount: tc.count, First: first, Last: tc.count - 1}
			if start.IsZero() || ok != tc.want || ok && got != want {
				t.Fatalf("got %+v, %t; want %+v, %t", got, ok, want, tc.want)
			}
			// Even a refused request must allow the original key to finish.
			for i := first; i < tc.count; i++ {
				if r.ReferenceWaitStart() != start {
					t.Fatal("reordering grace changed")
				}
				r.Push(frag(10, i, tc.count, []byte{1}), q)
			}
			checkRepairChain(t, q, 10, append(key, bytes.Repeat([]byte{1}, int(tc.count)-1)...), next)
		})
	}
}

func TestMissingReferenceRequiresHeldDependent(t *testing.T) {
	key, delta := []byte{0, 0, 1, 0x65}, []byte{0, 0, 1, 0x41}
	for _, tc := range []struct {
		name  string
		id    uint16
		data  []byte
		limit int
	}{
		{"key successor", 8, key, 2},
		{"not immediate", 9, delta, 2},
		{"no reserved slot", 8, delta, 1},
		{"invalid tag", 8, proto.PackVideo(3, false, delta), 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := Receiver{QueueLimit: tc.limit}
			q := make(chan AccessUnit, 2)
			r.Push(frag(7, 0, 2, delta[:2]), q)
			r.Push(frag(tc.id, 0, 1, tc.data), q)
			if _, ok := r.MissingReference(); ok || len(q) != 1 || !r.ReferenceWaitStart().IsZero() {
				t.Fatal("requested an unheld reference")
			}
		})
	}
}

func TestMissingReferenceSuperseded(t *testing.T) {
	var r Receiver
	q := make(chan AccessUnit, 3)
	key, delta := []byte{0, 0, 1, 0x65}, []byte{0, 0, 1, 0x41}
	r.Push(frag(65534, 1, 2, key[2:]), q)
	r.Push(frag(65535, 0, 1, delta), q)
	if req, ok := r.MissingReference(); !ok || req.FrameID != 65534 {
		t.Fatal("missing initial hold")
	}
	r.Push(frag(0, 0, 1, key), q)
	if _, ok := r.MissingReference(); ok {
		t.Fatal("requested a superseded key")
	}
	r.Push(frag(1, 1, 2, delta[2:]), q)
	r.Push(frag(2, 0, 1, delta), q)
	start := r.ReferenceWaitStart()
	want := proto.VideoRepair{FrameID: 1, FragCount: 2}
	if got, ok := r.MissingReference(); !ok || got != want {
		t.Fatalf("picked the wrong pending frame: %+v, %t", got, ok)
	}
	if _, c, e, d := r.Push(frag(65534, 0, 2, key[:2]), q); !c || e != 0 || d != 1 || r.ReferenceWaitStart() != start || r.TakePressureDrops() != 0 {
		t.Fatal("late key disturbed the new hold")
	}
	r.Push(frag(1, 0, 2, delta[:2]), q)
	checkRepairChain(t, q, 0, key, delta, delta)
}

func TestMissingReferenceWindowAndPressure(t *testing.T) {
	key := make([]byte, proto.VideoMTU)
	copy(key, []byte{0, 0, 1, 0x65})
	delta := []byte{0, 0, 1, 0x41}
	for _, mode := range []string{"window", "byte pressure", "finish at capacity"} {
		t.Run(mode, func(t *testing.T) {
			var r Receiver
			q := make(chan AccessUnit, 2)
			r.Push(frag(65535, 0, 3, key), q)
			r.Push(frag(65535, 1, 3, key), q)
			// A newer partial may advance the window right up to the
			// reference and fill the budget without invalidating the pair.
			n := uint16(1)
			if mode != "window" {
				n = MaxFragments - 2
			}
			for i := range n {
				r.Push(frag(frameWindow-1, i, MaxFragments, key), q)
			}
			r.Push(frag(0, 0, 1, delta), q)
			want := proto.VideoRepair{FrameID: 65535, FragCount: 3, First: 2, Last: 2}
			if got, ok := r.MissingReference(); !ok || got != want {
				t.Fatalf("lost an in-window reference: %+v, %t", got, ok)
			}
			if mode != "window" && r.assembler.pendingBytes != maxPendingBytes {
				t.Fatalf("expected full pending budget, got %d bytes", r.assembler.pendingBytes)
			}
			last := frag(65535, 2, 3, key)
			if mode == "finish at capacity" {
				if _, c, e, d := r.Push(last, q); !c || e+d != 0 {
					t.Fatal("last fragment must not need more pending bytes")
				}
				checkRepairChain(t, q, 65535, bytes.Repeat(key, 3), delta)
				return
			}
			packet := frag(frameWindow-1, n, MaxFragments, key)
			if mode == "window" {
				packet = frag(frameWindow, 0, 2, key)
			}
			if _, c, e, d := r.Push(packet, q); c || e != 1 || d != 0 {
				t.Fatal("expected only the reference to be evicted")
			}
			if _, ok := r.MissingReference(); ok || !r.ReferenceWaitStart().IsZero() || len(q) != 1 || (<-q).ID != 0 {
				t.Fatal("eviction did not release the dependent exactly once")
			}
			if _, c, e, d := r.Push(last, q); c || e+d != 0 || len(q) != 0 {
				t.Fatal("late repair revived an evicted frame")
			}
		})
	}
}
