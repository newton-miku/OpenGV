package desktopcore

import (
	"testing"

	"opengv/internal/proto"
)

func TestReceiverOlderCompletionDuringHold(t *testing.T) {
	key := proto.PackVideo(proto.HEVC, true, []byte{1})
	delta := proto.PackVideo(proto.HEVC, false, []byte{2})
	for _, stale := range []bool{true, false} {
		var r Receiver
		q := make(chan AccessUnit, 3)
		// The intervening key is either behind a released frame (65533),
		// or needed by the pending reference and its successor (65534).
		oldID, ref := uint16(65534), delta
		if stale {
			oldID, ref = 65533, key
			r.Push(frag(65534, 0, 1, delta), q)
			<-q
		}
		r.Push(frag(65535, 1, 2, ref[3:]), q)
		r.Push(frag(0, 0, 1, delta), q)
		_, c, e, d := r.Push(frag(oldID, 0, 1, key), q)
		if !c || e != 0 || r.ReferenceWaitStart().IsZero() || d+uint64(len(q)) != 1 || (d == 1) != stale {
			t.Errorf("stale=%t: completed=%t evicted=%d dropped=%d queued=%d held=%t", stale, c, e, d, len(q), !r.ReferenceWaitStart().IsZero())
			continue
		}
		want := len(q) + 2
		if _, c, e, d := r.Push(frag(65535, 0, 2, ref[:3]), q); !c || e+d != 0 || len(q) != want {
			t.Fatalf("stale=%t: incomplete chain: queued=%d evicted=%d dropped=%d", stale, len(q), e, d)
		}
		var o Order
		for len(q) != 0 {
			u := <-q
			_, key, _ := proto.UnpackVideo(u.Data)
			if decode, request := o.Accept(u.ID, key); !decode || request {
				t.Errorf("stale=%t: broken chain at %d", stale, u.ID)
			}
		}
		if o.Last() != 0 || !r.ReferenceWaitStart().IsZero() || r.tail.Load() != 0 {
			t.Errorf("stale=%t: missing final dependent", stale)
		}
	}
}

func TestReceiverPairWithOneFreeSlot(t *testing.T) {
	idr, delta := []byte{0, 0, 1, 0x65}, []byte{0, 0, 1, 0x41}
	for i := range 96 {
		var r Receiver
		q := make(chan AccessUnit, 2)
		id := uint16(65534 + i)
		r.Push(frag(id, 0, 1, idr), q)
		r.Push(frag(id+1, 0, 2, delta[:2]), q)
		r.Push(frag(id+2, 0, 1, delta), q)

		// Read the key after, before, or concurrently with the repair.
		// Every schedule must yield a decodable prefix, never a hole.
		first := make(chan uint16, 1)
		read := func() { first <- (<-q).ID }
		switch i % 3 {
		case 1:
			read()
		case 2:
			go read()
		}
		_, c, e, d := r.Push(frag(id+1, 1, 2, delta[2:]), q)
		close(q)
		if i%3 == 0 {
			read()
		}
		if got := <-first; got != id || !c || e != 0 || d > 1 || uint64(len(q))+d != 2 || !r.ReferenceWaitStart().IsZero() {
			t.Fatalf("key=%d got=%d completed=%t evicted=%d dropped=%d queued=%d", id, got, c, e, d, len(q))
		}
		if (i%3 == 1 && d != 0) || (<-q).ID != id+1 || (d == 0 && (<-q).ID != id+2) {
			t.Fatalf("broken prefix after %d", id)
		}
		var idle IdleRefresh
		for tick := range 5 {
			if idle.Due(&r, false) != (d == 1 && tick >= 1 && tick <= 3) {
				t.Fatalf("key=%d dropped=%d: wrong recovery at tick %d", id, d, tick)
			}
		}
	}
}

func TestReceiverHeldWindowEdge(t *testing.T) {
	delta := []byte{0, 0, 1, 0x41}
	for _, age := range []uint16{frameWindow, frameWindow + 1, 32767} {
		for _, count := range []uint16{1, 2} {
			var r Receiver
			q := make(chan AccessUnit, 2)
			r.Push(frag(65535, 0, 2, delta[:2]), q)
			r.Push(frag(0, 0, 1, delta), q)
			v, c, e, d := r.Push(frag(age, 0, count, delta), q)
			wantDrops, wantQueued := uint64(0), 1 // reference expired, held still in window
			if age > frameWindow {
				wantDrops, wantQueued = 1, 0
			}
			if count == 1 {
				wantQueued++
			}
			if !v || c != (count == 1) || e != 1 || d != wantDrops || len(q) != wantQueued || !r.ReferenceWaitStart().IsZero() {
				t.Errorf("age=%d count=%d: valid=%t completed=%t evicted=%d dropped=%d held=%t", age, count, v, c, e, d, !r.ReferenceWaitStart().IsZero())
			}
			for len(q) != 0 {
				if u := <-q; age-u.ID > frameWindow {
					t.Errorf("expired dependent %d published at %d", u.ID, age)
				}
			}
		}
	}
}

func TestReceiverWarmLimitAndPressure(t *testing.T) {
	q := make(chan AccessUnit, 7)
	var r Receiver
	key, delta := []byte{0, 0, 1, 0x65}, []byte{0, 0, 1, 0x41}
	push := func(id uint16, data []byte, drops, pressure uint64) {
		t.Helper()
		_, done, _, d := r.Push(frag(id, 0, 1, data), q)
		p := r.TakePressureDrops()
		if !done || d != drops || p != pressure || r.TakePressureDrops() != 0 {
			t.Fatalf("id=%d done=%t drops=%d pressure=%d", id, done, d, p)
		}
	}
	r.QueueLimit = 3
	push(1, key, 0, 0)
	push(2, delta, 0, 0)
	push(3, delta, 0, 0)
	push(4, delta, 1, 1) // actual pressure
	push(6, key, 3, 0)   // flush is not congestion
	push(5, delta, 1, 0) // late, already superseded
	push(7, delta, 0, 0)
	r.Push(frag(8, 0, 2, delta[:2]), q)
	push(9, delta, 0, 0)
	_, complete, _, d := r.Push(frag(8, 1, 2, delta[2:]), q)
	if !complete || d != 1 || r.TakePressureDrops() != 1 || len(q) != 3 {
		t.Fatal("held unit exceeded steady-state budget")
	}
	for _, id := range []uint16{6, 7, 8} {
		if (<-q).ID != id {
			t.Fatal("discarded a reference")
		}
	}
}

func TestReceiverWarmBacklogAtRepair(t *testing.T) {
	// After the grace window, an IDR can still repair and replace the
	// entire backlog. A dependent must not consume more than the limit.
	for _, key := range []bool{false, true} {
		var r Receiver
		q := make(chan AccessUnit, 8)
		idr, delta := []byte{0, 0, 1, 0x65}, []byte{0, 0, 1, 0x41}
		for i := range uint16(6) {
			r.Push(frag(i, 0, 1, delta), q)
		}
		r.Push(frag(6, 0, 2, delta[:2]), q)
		r.Push(frag(7, 0, 1, delta), q)
		r.QueueLimit = 3
		ref, before, pressure := delta, 4, uint64(5)
		if key {
			ref, before, pressure = idr, 6, 0
		}
		_, c, _, d := r.Push(frag(6, 1, 2, ref[2:]), q)
		if !c || !r.ReferenceWaitStart().IsZero() || len(q) > 3 || len(q)+int(d) != 8 || r.TakePressureDrops() != pressure {
			t.Fatalf("key=%t: queued=%d dropped=%d", key, len(q), d)
		}
		for len(q) > 0 {
			if id := (<-q).ID; int(id) != before {
				t.Fatalf("key=%t: got %d, want %d", key, id, before)
			}
			before++
		}
	}
}
