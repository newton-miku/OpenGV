package host

import (
	"image"
	"testing"
	"time"

	"opengv/internal/proto"
)

func TestReceiverInputRejectedTransitions(t *testing.T) {
	t.Run("failed-down-is-not-held", func(t *testing.T) {
		s, _ := newShutdownSession(false)
		var rejects, ups int
		s.inputOps.rejected = func() int { return rejects }
		press := func(_ int, down bool) {
			if down {
				rejects++
			} else {
				ups++
			}
		}
		s.inputOps.button = press
		s.inputOps.key = func(vk, _ int, down, _ bool) { press(vk, down) }
		pressShutdownInputs(s)
		s.stopInput()
		if ups != 0 || s.inputRejected != 2 {
			t.Fatalf("rejected presses generated %d releases, failures = %d", ups, s.inputRejected)
		}
	})

	for _, name := range []string{"scan", "legacy", "blur"} {
		t.Run(name, func(t *testing.T) {
			s, effects := newShutdownSession(false)
			var rejects int
			s.inputOps.rejected = func() int { return rejects }
			key, button := s.inputOps.key, s.inputOps.button
			s.inputOps.key = func(vk, scan int, down, ext bool) {
				if !down {
					rejects++
					return
				}
				key(vk, scan, down, ext)
			}
			s.inputOps.button = func(b int, down bool) {
				if !down {
					rejects++
					return
				}
				button(b, down)
			}
			pressShutdownInputs(s)
			if name == "blur" {
				s.inputOwner = proto.WindowStream{ID: 1, Stream: 1}
				s.releaseApp(s.inputOwner)
			} else {
				up := proto.InputEvent{Type: proto.InKey, P1: 13, P2: 28, P4: 1}
				if name == "legacy" {
					up.P2, up.P4 = 0, 0
				}
				s.applyInput(up)
				s.applyInput(proto.InputEvent{Type: proto.InMouseBtn, P1: 1})
			}
			s.inputOps.key, s.inputOps.button = key, button
			s.stopInput()
			s.stopInput()
			blockShutdownInput(t, effects, []string{"key 13 28 true true", "button 1 true", "key 13 28 false true", "button 1 false"})
			if s.inputRejected != 2 || len(s.heldKey)+len(s.heldBtn) != 0 {
				t.Fatalf("rejected = %d, held = %d", s.inputRejected, len(s.heldKey)+len(s.heldBtn))
			}
		})
	}
}

func TestReceiverInputShutdownDuringWindowPrepare(t *testing.T) {
	for _, origin := range []string{"local", "host"} {
		t.Run(origin, func(t *testing.T) {
			s, effects := newShutdownSession(false)
			s.h = &Host{}
			ended := make(chan struct{})
			s.inputLocalDone = ended
			c := &appCapture{WindowStream: proto.WindowStream{ID: 1, Stream: 1}, size: image.Pt(320, 200)}
			q := proto.AppWindowRequest{Op: proto.WindowInput, WindowStream: c.WindowStream, Event: proto.InputEvent{Type: proto.InMouseBtn, P1: 1, P2: 1}}
			s.appInput(c, q, func(image.Point, int32, int32, bool, bool) bool {
				if origin == "local" {
					close(ended)
				} else {
					s.h.closing.Store(true)
				}
				return true
			})
			pressShutdownInputs(s)
			s.stopInput()
			blockShutdownInput(t, effects, nil)
		})
	}
}

func TestReceiverInputWindowBurst(t *testing.T) {
	// Stall only the window worker. The control reader must still get past
	// the button release to answer a ping, with no native window involved.
	s, _ := newShutdownSession(false)
	viewer, server := watchTestPipe(t)
	s.c, s.apps, s.limitedAssist = server, newAppWindowHub(), true
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer server.Close()
		s.controlLoop()
	}()
	defer func() { viewer.Close(); <-done }()
	q := proto.AppWindowRequest{Op: proto.WindowInput, WindowStream: proto.WindowStream{ID: 1, Stream: 1}}
	send := func(e proto.InputEvent) {
		t.Helper()
		q.Event = e
		if err := proto.WriteMsg(viewer, proto.CtrlAppWindowRequest, proto.Blob(q.Marshal())); err != nil {
			t.Fatal(err)
		}
	}
	send(proto.InputEvent{Type: proto.InMouseBtn, P1: 1, P2: 1})
	for range 512 {
		q.X++
		send(proto.InputEvent{Type: proto.InMouseAbs})
	}
	send(proto.InputEvent{Type: proto.InMouseBtn, P1: 1})
	if err := proto.WriteMsg(viewer, proto.CtrlPing, nil); err != nil {
		t.Fatal(err)
	}
	readWatchTestType(t, viewer, proto.CtrlPong)
	for i, want := range []proto.InputEvent{
		{Type: proto.InMouseBtn, P1: 1, P2: 1},
		{Type: proto.InMouseAbs},
		{Type: proto.InMouseBtn, P1: 1},
	} {
		got := takeWindowRequest(t, s.apps)
		if got.Event != want || got.WindowStream != q.WindowStream || (i != 0 && got.X != 512) {
			t.Fatalf("wrong queued input at %d: %+v", i, got)
		}
	}
	if len(s.apps.ready) != 0 {
		t.Fatal("redundant motion remained after the button release")
	}
}

func takeWindowRequest(t *testing.T, a *appWindowHub) proto.AppWindowRequest {
	t.Helper()
	select {
	case <-a.ready:
		return a.dequeue()
	default:
		t.Fatal("missing wake for queued window request")
		return proto.AppWindowRequest{}
	}
}

func TestReceiverInputWindowPressure(t *testing.T) {
	a := newAppWindowHub()
	motion := proto.AppWindowRequest{Op: proto.WindowInput, WindowStream: proto.WindowStream{ID: 1, Stream: 1}, Event: proto.InputEvent{Type: proto.InMouseAbs}}
	next := motion
	next.Stream++
	key := motion
	key.Event = proto.InputEvent{Type: proto.InKey, P1: 'A', P3: 1}
	// Neither a stream change nor a discrete input can be crossed by a move.
	for _, q := range []proto.AppWindowRequest{motion, next, key, next} {
		if !a.enqueue(q) {
			t.Fatal("unexpected overflow")
		}
	}
	for _, q := range []proto.AppWindowRequest{motion, next, key, next} {
		if got := takeWindowRequest(t, a); got != q {
			t.Fatalf("out of order: %+v, want %+v", got, q)
		}
	}
	limit := cap(a.requests)
	for range limit {
		if !a.enqueue(motion) {
			t.Fatal("motion closed the stream")
		}
		motion, next = next, motion
	}
	if len(a.requests) != limit {
		t.Fatal("merged unrelated streams")
	}
	key.Event.P3 = 0
	blur := proto.AppWindowRequest{Op: proto.WindowBlur, WindowStream: key.WindowStream}
	if !a.enqueue(key) || !a.enqueue(blur) || len(a.requests) != limit {
		t.Fatal("motion displaced a release or defeated the queue bound")
	}
	for range limit - 2 {
		if !windowMotion(takeWindowRequest(t, a)) {
			t.Fatal("discrete input overtook an older retained request")
		}
	}
	if takeWindowRequest(t, a) != key || takeWindowRequest(t, a) != blur {
		t.Fatal("lost release or blur")
	}
	for range limit {
		if !a.enqueue(key) {
			t.Fatal("unexpected discrete overflow")
		}
	}
	if !a.enqueue(motion) || a.enqueue(blur) || len(a.requests) != limit {
		t.Fatal("an all-discrete backlog must drop only motion or fail closed")
	}
}

func TestReceiverInputWindowConcurrentDrain(t *testing.T) {
	a := newAppWindowHub()
	complete := make(chan int, 1)
	go func() {
		var keys int
		for {
			select {
			case <-a.done:
				return
			case <-a.ready:
				q := a.dequeue()
				if q.Op == proto.WindowBlur {
					complete <- keys
					return
				}
				if q.Event.Type == proto.InKey {
					keys++
				}
			}
		}
	}()
	defer close(a.done)
	q := proto.AppWindowRequest{Op: proto.WindowInput, WindowStream: proto.WindowStream{ID: 1, Stream: 1}}
	for i := range 64 {
		q.Event = proto.InputEvent{Type: proto.InMouseAbs}
		for range 64 {
			q.X++
			if !a.enqueue(q) {
				t.Fatal("motion overflow")
			}
		}
		q.Event = proto.InputEvent{Type: proto.InKey, P1: 'W', P3: int32(1 - i%2)}
		if !a.enqueue(q) {
			t.Fatal("lost a key transition")
		}
	}
	if !a.enqueue(proto.AppWindowRequest{Op: proto.WindowBlur, WindowStream: q.WindowStream}) {
		t.Fatal("lost blur")
	}
	select {
	case n := <-complete:
		if n != 64 {
			t.Fatalf("received %d key transitions", n)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("lost wake while draining requests")
	}
}
