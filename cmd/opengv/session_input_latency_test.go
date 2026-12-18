package main

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/egoist/mygo/ui"

	"opengv/internal/desktopui"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

// Only the number and duration of control writes matter; discard the payload.
type inputLatencyWire struct {
	nat.DesktopLink
	delay          time.Duration
	writes, failAt int
}

func (w *inputLatencyWire) WriteControl(_ context.Context, typ uint32, _ []byte) error {
	if typ != proto.CtrlInputEvent {
		return errors.New("unexpected control message")
	}
	w.writes++
	time.Sleep(w.delay)
	if w.writes == w.failAt {
		return errors.New("simulated write failure")
	}
	return nil
}

func startLatencyQueue(t *testing.T, q *liveInputQueue, w *inputLatencyWire) func() {
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- q.run(ctx, &liveLink{desktop: w, desktopCtx: ctx}) }()
	return func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
}

func latencyMove(rel bool, dx int32) desktopui.SessionInput {
	return desktopui.SessionInput{
		Event:  ui.InputEvent{Kind: desktopui.InputPointerMove, Pointer: ui.PointerMouse, Button: -1},
		Inside: true, Rel: rel, X: dx, DX: dx,
	}
}

func checkInputLatency(t *testing.T, q *liveInputQueue, now time.Time, wait, write time.Duration, n int) {
	t.Helper()
	if a, b, c := q.latencyP95(now); a != wait || b != write || c != n {
		t.Fatalf("wait/write P95 and count = %v/%v, %d; want %v/%v, %d", a, b, c, wait, write, n)
	}
}

func TestLiveInputLatencyCoalescing(t *testing.T) {
	for _, tc := range []struct {
		name string
		rel  bool
		wait time.Duration
	}{
		{"latest absolute", false, 5 * time.Millisecond},
		{"oldest relative", true, 16 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				q := newLiveInputQueue(1)
				time.Sleep(4 * time.Second) // idle time before input is not queueing
				q.handle(latencyMove(tc.rel, 1))
				time.Sleep(11 * time.Millisecond)
				q.handle(latencyMove(tc.rel, 2))
				time.Sleep(5 * time.Millisecond)
				w := &inputLatencyWire{delay: 3 * time.Millisecond}
				defer startLatencyQueue(t, q, w)()
				time.Sleep(w.delay)
				synctest.Wait()
				checkInputLatency(t, q, time.Now(), tc.wait, w.delay, 1)
				if w.writes != 1 {
					t.Fatal("coalesced motion must produce one write")
				}
			})
		})
	}
}

func TestLiveInputLatencyCompleteItemsOnly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		click := desktopui.SessionInput{Inside: true, Event: ui.InputEvent{Kind: ui.InputPointerDown, Pointer: ui.PointerMouse}}
		q := newLiveInputQueue(1)
		q.handle(latencyMove(true, 1))
		q.handle(latencyMove(true, -1))
		q.handle(desktopui.SessionInput{Event: ui.InputEvent{Kind: ui.InputKeyUp, Code: ui.CodeKeyA}})
		q.handle(click)
		q.handle(click) // duplicate edge
		time.Sleep(7 * time.Millisecond)
		w := &inputLatencyWire{delay: 2 * time.Millisecond}
		defer startLatencyQueue(t, q, w)()
		time.Sleep(2 * w.delay)
		synctest.Wait()
		checkInputLatency(t, q, time.Now(), 7*time.Millisecond, 2*w.delay, 1)
		if w.writes != 2 {
			t.Fatal("expected only the position and button writes")
		}

		failed := newLiveInputQueue(1)
		failed.handle(click)
		if err := failed.run(t.Context(), &liveLink{desktop: &inputLatencyWire{failAt: 2}}); err == nil {
			t.Fatal("partial write unexpectedly succeeded")
		}
		checkInputLatency(t, failed, time.Now(), 0, 0, 0)
	})
}

func TestLiveInputLatencyResetDuringWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := newLiveInputQueue(1)
		q.handle(desktopui.SessionInput{Inside: true, Rel: true, Event: ui.InputEvent{Kind: ui.InputPointerDown, Pointer: ui.PointerMouse}})
		w := &inputLatencyWire{delay: time.Millisecond}
		defer startLatencyQueue(t, q, w)()
		time.Sleep(w.delay)
		synctest.Wait()
		checkInputLatency(t, q, time.Now(), 0, w.delay, 1)

		q.handle(latencyMove(true, 1))
		synctest.Wait() // writer is blocked in the second write
		q.handle(latencyMove(false, 2))
		ack := q.requestReset()
		checkInputLatency(t, q, time.Now(), 0, 0, 0)
		<-ack
		time.Sleep(time.Second)
		synctest.Wait()
		if w.writes != 3 {
			t.Fatal("expected the in-flight write and synthetic release, but not the discarded move")
		}
		checkInputLatency(t, q, time.Now(), 0, 0, 0)
		q.handle(latencyMove(false, 3))
		time.Sleep(time.Second)
		synctest.Wait()
		checkInputLatency(t, q, time.Now(), 0, w.delay, 1)
	})
}

func TestLiveInputLatencyWindowAndReadRate(t *testing.T) {
	q := newLiveInputQueue(1)
	const at = 5 * time.Second
	now := q.started.Add(at)
	q.recordLatency(0, 0, at-3*time.Second) // expired
	for i := time.Duration(1); i <= 20; i++ {
		done := at - time.Second + i*time.Millisecond
		write := (21 - i) * 2 * time.Millisecond
		q.recordLatency(done-write-i*time.Millisecond, done-write, done)
	}
	q.recordLatency(at, at, at+time.Nanosecond) // not completed at the first read
	checkInputLatency(t, q, now, 19*time.Millisecond, 38*time.Millisecond, 20)
	checkInputLatency(t, q, now.Add(time.Second-time.Nanosecond), 19*time.Millisecond, 38*time.Millisecond, 20)
	checkInputLatency(t, q, now.Add(time.Second), 19*time.Millisecond, 38*time.Millisecond, 21)
	checkInputLatency(t, q, now.Add(3*time.Second), 0, time.Nanosecond, 1)
	checkInputLatency(t, q, now.Add(3*time.Second+time.Nanosecond), 0, 0, 0)
	checkInputLatency(t, q, now.Add(10*time.Second), 0, 0, 0)
}

func TestLiveInputLatencyEarlyPollExpiresOnlyOldSamples(t *testing.T) {
	q := newLiveInputQueue(1)
	const ms = time.Millisecond
	now := q.started.Add(3 * time.Second)
	checkInputLatency(t, q, now, 0, 0, 0)
	q.recordLatency(0, 10*ms, 30*ms)
	q.recordLatency(2900*ms, 2901*ms, 2903*ms)
	checkInputLatency(t, q, now, 10*ms, 20*ms, 2)
	q.recordLatency(3100*ms, 3104*ms, 3109*ms)
	// A slightly early UI tick should neither lose the second sample nor
	// include the third until the next permitted snapshot.
	checkInputLatency(t, q, now.Add(999*ms), ms, 2*ms, 1)
	checkInputLatency(t, q, now.Add(time.Second), 4*ms, 5*ms, 2)
}

func TestLiveInputLatencyBoundedValidSamples(t *testing.T) {
	q := newLiveInputQueue(1)
	for i := time.Duration(1); i <= 600; i++ {
		done := time.Second + i*time.Microsecond
		q.recordLatency(done-601*time.Microsecond, done-(601-i)*time.Microsecond, done)
	}
	q.recordLatency(-1, 0, time.Second)
	q.recordLatency(time.Second, 0, time.Second)
	q.recordLatency(0, time.Second, time.Second-1)
	// Newest 512: wait 89..600, write 512..1. Nearest rank = 487.
	checkInputLatency(t, q, q.started.Add(2*time.Second), 575*time.Microsecond, 487*time.Microsecond, 512)
}

func TestLiveInputLatencyConcurrent(t *testing.T) {
	q := newLiveInputQueue(1)
	defer startLatencyQueue(t, q, &inputLatencyWire{})()
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			for range 2000 {
				wait, write, n := q.latencyP95(time.Now())
				if wait < 0 || write < 0 || n < 0 || n > 512 || (n == 0 && (wait != 0 || write != 0)) {
					t.Error("inconsistent latency snapshot")
					return
				}
			}
		})
	}
	for i := range 2000 {
		q.handle(latencyMove(false, 1))
		if i%50 == 0 {
			<-q.requestReset()
		}
	}
	wg.Wait()
}

func TestLiveInputLatencyEnqueueAllocs(t *testing.T) {
	q := newLiveInputQueue(1)
	if n := testing.AllocsPerRun(1000, func() {
		q.handle(latencyMove(false, 1))
		q.handle(latencyMove(false, 2))
		q.handle(latencyMove(true, 1))
		q.handle(latencyMove(true, -1))
	}); n != 0 {
		t.Fatalf("motion enqueue and merge allocated %v times", n)
	}
}
