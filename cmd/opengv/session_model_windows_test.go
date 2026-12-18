package main

import (
	"context"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
)

func TestModelMailboxCoalescesBlockedPost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var workers sync.WaitGroup
		unblock := make(chan struct{})
		resume := sync.OnceFunc(func() { close(unblock) })
		defer resume()

		type snapshot struct {
			status        string
			width, height int
			ended         bool
		}
		var queued []func()
		var shown []snapshot
		box := newModelMailbox(ctx, &workers, func(fn func()) {
			queued = append(queued, fn)
			<-unblock
		}, func(m liveSessionModel, w, h int) {
			shown = append(shown, snapshot{m.status, w, h, m.ended})
		})

		box.publish(liveSessionModel{status: "connecting"}, 0, 0)
		synctest.Wait() // The native wake has entered post and cannot return yet.
		for i := range 128 {
			box.publish(liveSessionModel{status: "resizing"}, 640+2*i, 480+2*i)
		}
		box.publish(liveSessionModel{status: "ready"}, 1920, 1080)
		synctest.Wait()
		if len(queued) != 1 || len(shown) != 0 {
			t.Fatalf("blocked post: posts=%d shown=%v", len(queued), shown)
		}

		// The UI can run the callback before post returns. The renderer must
		// still be able to leave one more wake and replace its pending model.
		queued[0]()
		want := []snapshot{{"ready", 1920, 1080, false}}
		if !slices.Equal(shown, want) {
			t.Fatalf("first callback missed the latest model or size: %v", shown)
		}
		box.publish(liveSessionModel{status: "switching"}, 1920, 1080)
		box.publish(liveSessionModel{status: "switched"}, 1280, 720)
		resume()
		synctest.Wait()
		if len(queued) != 2 || !slices.Equal(shown, want) {
			t.Fatalf("pending wake: posts=%d shown=%v", len(queued), shown)
		}

		// Post has returned but the UI has not consumed the second callback.
		box.publish(liveSessionModel{status: "disconnected", ended: true}, 0, 0)
		synctest.Wait()
		queued[1]()
		synctest.Wait()
		want = append(want, snapshot{"disconnected", 0, 0, true})
		if len(queued) != 2 || !slices.Equal(shown, want) {
			t.Fatalf("final model: posts=%d shown=%v", len(queued), shown)
		}
		cancel()
		workers.Wait()
	})
}

func TestModelMailboxCloseWithoutUI(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var workers sync.WaitGroup
		var queued []func()
		box := newModelMailbox(ctx, &workers, func(fn func()) {
			queued = append(queued, fn)
		}, func(liveSessionModel, int, int) {
			t.Error("applied a model without a live UI callback")
		})

		box.publish(liveSessionModel{status: "connecting"}, 0, 0)
		synctest.Wait()
		for range 128 {
			box.publish(liveSessionModel{status: "ready"}, 800, 600)
		}
		synctest.Wait()
		cancel()
		workers.Wait() // Closing must not depend on the UI pumping its queue.
		if len(queued) != 1 {
			t.Fatalf("unserviced UI accumulated %d callbacks, want one", len(queued))
		}
		// A render already in progress can finish after the window closes.
		box.publish(liveSessionModel{status: "late"}, 1024, 768)
		queued[0]()
		for range 128 {
			box.publish(liveSessionModel{ended: true}, 0, 0)
		}
		synctest.Wait()
		if len(queued) != 1 {
			t.Fatalf("posted after close: %d callbacks", len(queued))
		}
	})
}

func TestModelMailboxCancelWithPendingWake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var workers sync.WaitGroup
		unblock := make(chan struct{})
		var posts, applies int
		box := newModelMailbox(ctx, &workers, func(fn func()) {
			posts++
			fn()
			<-unblock
		}, func(liveSessionModel, int, int) { applies++ })

		box.publish(liveSessionModel{status: "ready"}, 800, 600)
		synctest.Wait()
		box.publish(liveSessionModel{status: "pending"}, 960, 540)
		cancel()
		close(unblock)
		workers.Wait()
		if posts != 1 || applies != 1 {
			t.Fatalf("canceled wake reached the UI: posts=%d applies=%d", posts, applies)
		}
	})
}

func TestModelMailboxCanceledBeforeStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		var workers sync.WaitGroup
		box := newModelMailbox(ctx, &workers, func(func()) {
			t.Error("posted to an already closed window")
		}, func(liveSessionModel, int, int) {
			t.Error("applied to an already closed window")
		})
		box.publish(liveSessionModel{status: "late"}, 800, 600)
		workers.Wait()
		// Even with no receiver left, publications must never await a wake.
		box.publish(liveSessionModel{ended: true}, 0, 0)
	})
}

func TestModelMailboxConcurrentPublishAndDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var workers sync.WaitGroup
		unblock := make(chan struct{})
		last := 0
		box := newModelMailbox(ctx, &workers, func(fn func()) { fn() }, func(m liveSessionModel, w, h int) {
			n := m.displayIndex
			if n <= last || w != 2*n || h != 3*n {
				t.Errorf("out-of-order or torn snapshot: index=%d after %d, size=%dx%d", n, last, w, h)
			}
			last = n
			if n == 1 {
				<-unblock
			}
		})
		publish := func(i int) {
			box.publish(liveSessionModel{displayIndex: i}, 2*i, 3*i)
		}
		publish(1)
		synctest.Wait()
		publish(2) // The UI is still inside apply for the first snapshot.
		close(unblock)
		synctest.Wait()
		if last != 2 {
			t.Fatalf("lost the update published during apply, got index %d", last)
		}
		const count = 256
		for i := 3; i <= count; i++ {
			publish(i)
		}
		synctest.Wait()
		cancel()
		workers.Wait()
		if last != count {
			t.Fatalf("last published index %d, got %d", count, last)
		}
	})
}
