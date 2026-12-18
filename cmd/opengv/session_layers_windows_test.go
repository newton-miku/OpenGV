package main

import (
	"context"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

func TestPresenterSlowWakeKeepsLatest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var workers sync.WaitGroup
		var posts int
		var shown []byte
		var last string
		var pixelsOnly bool
		p := &livePresenter{
			apply: func(m liveSessionModel, f liveFrame) []byte {
				last = m.status
				shown = append(shown, f.pix[0])
				return nil
			},
		}
		p.scheduleVideo = videoNotifications(ctx, &workers, func(drain func() bool) {
			posts++
			// The UI may even process a notification before the OS
			// returns to the caller of the native post.
			time.Sleep(82 * time.Millisecond)
			pixelsOnly = drain()
			time.Sleep(82 * time.Millisecond)
		})
		start := time.Now()
		for i := byte(1); i <= 12; i++ {
			p.frame(2, 2, []byte{i, 0, 0, 0, 0, 0}, nil)
			time.Sleep(time.Second / 144)
		}
		synctest.Wait()
		if time.Since(start) >= 84*time.Millisecond || posts != 1 || len(shown) != 1 || shown[0] != 12 {
			t.Fatalf("decoder waited for wake or queued old pixels: %v, %d, %v", time.Since(start), posts, shown)
		}
		p.frame(2, 2, []byte{13, 0, 0, 0, 0, 0}, nil)
		p.update(func(m *liveSessionModel) { m.status = "ready" })
		p.frame(2, 2, []byte{14, 0, 0, 0, 0, 0}, nil)
		time.Sleep(164 * time.Millisecond)
		synctest.Wait()
		if posts != 2 || pixelsOnly || last != "ready" || len(shown) != 2 || shown[1] != 14 {
			t.Fatalf("pending model or pixels lost: %d, %q, %v", posts, last, shown)
		}
		p.frame(2, 2, make([]byte, 6), nil)
		p.close()
		cancel()
		workers.Wait()
		if posts != 2 || len(shown) != 2 {
			t.Fatal("posted after closing the viewer")
		}
	})
}

func TestPresenterLayerCadence(t *testing.T) {
	var queued func()
	var video, models int
	var last liveSessionModel
	var shown []byte
	var display int
	p := &livePresenter{model: liveSessionModel{displays: []string{"A", "B"}}}
	p.schedule = func(fn func()) {
		if queued != nil {
			t.Fatal("second callback in mailbox")
		}
		queued = fn
	}
	flush := func() {
		t.Helper()
		if queued == nil {
			t.Fatal("missing callback")
		}
		fn := queued
		queued = nil
		fn()
	}
	p.applyVideo = func(f liveFrame, index int) []byte {
		video++
		display = index
		old := shown
		shown = f.pix
		return old
	}
	p.apply = func(m liveSessionModel, f liveFrame) []byte {
		models++
		last = m
		if f.pix != nil && !m.ended {
			return p.applyVideo(f, m.displayIndex)
		}
		return nil
	}
	in := make([]byte, 6)
	for i := 0; i < 144; i++ {
		in[0] = byte(i)
		p.frame(2, 2, in, nil)
		if i > 0 && shown[0] != byte(i-1) {
			t.Fatal("overwrote displayed pixels")
		}
		flush()
	}
	if video != 144 || models != 1 {
		t.Fatalf("video %d model %d", video, models)
	}
	p.frame(2, 2, in, nil)
	p.update(func(m *liveSessionModel) { m.stats.Duration = "00:01" })
	p.frame(2, 2, in, &liveDisplayCommit{index: 1})
	in[0] = 5
	p.frame(2, 2, in, nil)
	flush()
	if display != 1 || shown[0] != 5 || models != 2 || last.stats.Duration != "00:01" || last.displayName != "B" {
		t.Fatal("state or same-size display switch lost to coalescing")
	}
	p.frame(4, 2, make([]byte, 12), nil)
	flush()
	if last.stats.Resolution != "4 × 2" || models != 3 {
		t.Fatal("missing resize")
	}
	p.update(func(m *liveSessionModel) { m.status = "static" })
	flush()
	if video != 146 || models != 4 || last.status != "static" {
		t.Fatal("static UI required a frame")
	}
	p.frame(4, 2, make([]byte, 12), nil)
	p.update(func(m *liveSessionModel) { m.ended = true })
	flush()
	if !last.ended || video != 146 {
		t.Fatal("ended session repainted video")
	}
	p.close()
}

func TestPresenterBoundedCopies(t *testing.T) {
	p := &livePresenter{schedule: func(func()) {}}
	in := make([]byte, 6)
	p.frame(2, 2, in, nil)
	p.frame(2, 2, in, nil)
	if n := testing.AllocsPerRun(100, func() { p.frame(2, 2, in, nil) }); n != 0 {
		t.Fatalf("pending frames should reuse storage: %g allocations", n)
	}
	p.close()
}

func TestPresenterBurstReuse(t *testing.T) {
	var displayed []byte
	p := &livePresenter{
		schedule: func(func()) {},
		apply: func(_ liveSessionModel, f liveFrame) []byte {
			old := displayed
			displayed = f.pix
			return old
		},
	}
	defer p.close()
	in := make([]byte, 6)
	buffers := map[*byte]bool{}
	for i := 0; i < 144; i++ {
		for j := 0; j < 2; j++ {
			in[0] = byte(i)
			p.frame(2, 2, in, nil)
			buffers[&p.pending.pix[0]] = true
			if i > 0 && displayed[0] != byte(i-1) {
				t.Fatal("reused active buffer")
			}
		}
		p.flush()
	}
	if len(buffers) != 3 {
		t.Fatalf("expected displayed, pending and copying buffers; used %d", len(buffers))
	}
}

// Model the one outstanding PostVideo callback, not an unbounded slice.
func presenterMailbox(t *testing.T, p *livePresenter) (drain func(bool), idle func()) {
	t.Helper()
	var pending func() bool
	p.scheduleVideo = func(fn func() bool) {
		if pending != nil {
			t.Fatal("second callback in mailbox")
		}
		pending = fn
	}
	idle = func() {
		t.Helper()
		if pending != nil {
			t.Fatal("unexpected UI callback")
		}
	}
	drain = func(want bool) {
		t.Helper()
		if pending == nil {
			t.Fatal("missing UI callback")
		}
		fn := pending
		pending = nil
		if got := fn(); got != want {
			t.Fatalf("paint only = %t, want %t", got, want)
		}
		idle()
	}
	return drain, idle
}

func TestPresenterPaintOnlyDrain(t *testing.T) {
	var last liveSessionModel
	var pixels int
	p := &livePresenter{
		model:      liveSessionModel{displays: []string{"A", "B"}},
		apply:      func(m liveSessionModel, f liveFrame) []byte { last = m; return nil },
		applyVideo: func(liveFrame, int) []byte { pixels++; return nil },
	}
	check, _ := presenterMailbox(t, p)
	frame := func() { p.frame(2, 2, make([]byte, 6), nil) }
	frame()
	check(false) // first frame
	frame()
	frame()
	check(true)
	frame()
	p.update(func(m *liveSessionModel) { m.stats.RTT = "5 ms" })
	frame()
	check(false) // model change during a pending repaint
	if last.stats.RTT != "5 ms" {
		t.Fatal("stale UI")
	}
	frame()
	p.frame(2, 2, make([]byte, 6), &liveDisplayCommit{index: 1})
	check(false)
	if last.displayName != "B" {
		t.Fatal("stale display")
	}
	frame()
	p.close()
	check(false)
	if pixels != 1 {
		t.Fatal("closed presenter updated image")
	}
}

func TestPresenterMinimizedMailbox(t *testing.T) {
	var last liveSessionModel
	var shown []byte
	var models int
	p := &livePresenter{}
	defer p.close()
	drain, idle := presenterMailbox(t, p)
	p.applyVideo = func(f liveFrame, _ int) []byte {
		if len(f.pix) != 6 {
			t.Fatalf("unexpected frame size: %d", len(f.pix))
		}
		old := shown
		shown = f.pix
		return old
	}
	p.apply = func(m liveSessionModel, f liveFrame) []byte {
		models++
		last = m
		if f.pix != nil {
			return p.applyVideo(f, m.displayIndex)
		}
		return nil
	}
	in := make([]byte, 6)
	frame := func(v byte) {
		in[0] = v
		p.frame(2, 2, in, nil)
		in[0] = 0 // decoder immediately reuses the borrowed buffer
	}

	p.setMinimized(true)
	idle()
	p.update(func(m *liveSessionModel) { m.quality.authorized, m.status = true, "waiting" })
	drain(false)
	frame(1)
	drain(false)
	if !last.videoReady || !last.quality.authorized || last.status != "" || len(shown) == 0 || shown[0] != 1 {
		t.Fatal("first frame or admission lost while minimized")
	}

	for i := range 1024 {
		frame(byte(i))
		idle()
	}
	if n := testing.AllocsPerRun(100, func() { frame(41) }); n != 0 {
		t.Fatalf("parked frames allocated %g times", n)
	}
	idle()
	p.update(func(m *liveSessionModel) { m.privacy = true })
	frame(42) // a final picture arrives while the model callback is queued
	p.update(func(m *liveSessionModel) { m.stats.RTT = "5 ms" })
	drain(false)
	if !last.privacy || last.stats.RTT != "5 ms" || !last.quality.authorized || shown[0] != 1 {
		t.Fatal("model lost or update consumed parked pixels")
	}
	if submitted, replaced := p.frameCounts(); submitted != 1 || replaced != 0 {
		t.Fatalf("parked frames counted as UI work: %d submitted, %d replaced", submitted, replaced)
	}
	p.setMinimized(false)
	p.setMinimized(false)
	drain(true) // no further frame arrives on a still desktop
	if shown[0] != 42 || models != 3 {
		t.Fatal("restore did not paint just the latest frame")
	}

	frame(43) // already posted when the minimize event arrives
	p.setMinimized(true)
	frame(44)
	drain(false)
	if shown[0] != 42 || models != 3 {
		t.Fatal("stale callback consumed a parked frame")
	}
	p.setMinimized(false)
	p.setMinimized(true)
	p.setMinimized(false)
	drain(true)
	if shown[0] != 44 {
		t.Fatal("rapid restore lost the final frame")
	}
	p.setMinimized(true)
	frame(45)
	p.update(func(m *liveSessionModel) { m.privacy = false })
	p.setMinimized(false)
	drain(false) // restore must share the already posted model callback
	if last.privacy || shown[0] != 45 || models != 4 {
		t.Fatal("restore lost the queued model or its pixels")
	}
	p.setMinimized(true)
	p.setMinimized(false)
	idle()
}

func TestPresenterMinimizedDecodeProgress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := decoderSample(4, 4, "system-memory")
		r := startDecodeRig(false, false, false, d.open)
		defer r.cancel()
		p := r.link.presenter
		p.setMinimized(true)
		r.send(1, true)
		r.checkPath(t, "system-memory", true)
		for id := uint16(2); id <= 60; id++ {
			r.send(id, false)
		}
		decoderTicks(6) // No more input on a healthy still picture.
		r.wire.keyframesOnly(t, 0)
		if d.feeds != 60 || d.pops != 60 || r.link.decodeStats.count() != 60 {
			t.Fatalf("broken decode chain: feeds=%d pops=%d", d.feeds, d.pops)
		}
		if submitted, _ := p.frameCounts(); submitted != 1 {
			t.Fatalf("minimized submissions = %d, want only the first", submitted)
		}
		p.setMinimized(false)
		r.send(61, false) // the next dependent picture must still be accepted
		r.wire.keyframesOnly(t, 0)
		if submitted, _ := p.frameCounts(); submitted != 3 || d.pops != 61 {
			t.Fatalf("restore: submissions=%d pops=%d", submitted, d.pops)
		}
	})
}

func TestPresenterMinimizedDisplayChanges(t *testing.T) {
	var last liveSessionModel
	var next liveFrame
	p := &livePresenter{
		model:           liveSessionModel{displays: []string{"A", "B"}, displaySwitchV1: true},
		displayRequests: make(chan int, 1),
		apply:           func(m liveSessionModel, f liveFrame) []byte { last, next = m, f; return nil },
	}
	defer p.close()
	drain, idle := presenterMailbox(t, p)
	p.frame(2, 2, make([]byte, 6), nil)
	drain(false)
	p.setMinimized(true)
	if !p.requestDisplay(1) {
		t.Fatal("display request rejected")
	}
	drain(false)
	if !last.displayBusy || next.pix != nil {
		t.Fatal("request must not commit a display")
	}
	p.frame(2, 2, make([]byte, 6), &liveDisplayCommit{index: 1})
	p.frame(2, 2, []byte{7, 0, 0, 0, 0, 0}, nil)
	drain(false)
	if last.displayBusy || last.displayName != "B" || last.displayIndex != 1 || len(next.pix) != 6 || next.pix[0] != 7 {
		t.Fatal("same-size commit lost its latest pixels")
	}
	p.frame(4, 2, make([]byte, 12), nil)
	p.update(func(m *liveSessionModel) { m.audioReady = true })
	drain(false)
	if last.stats.Resolution != "4 × 2" || next.w != 4 || !last.audioReady {
		t.Fatal("resize split from pixels or model")
	}
	p.setMinimized(false)
	idle()
}

func TestPresenterMinimizedHandles(t *testing.T) {
	for _, stop := range []string{"disconnect", "close", "close during restore"} {
		t.Run(stop, func(t *testing.T) {
			var owned liveFrame
			var ended bool
			p := &livePresenter{
				model:      liveSessionModel{videoReady: true},
				frameW:     2,
				frameH:     2,
				applyVideo: func(f liveFrame, _ int) []byte { owned = f; return nil },
				apply: func(m liveSessionModel, f liveFrame) []byte {
					ended = m.ended
					f.release()
					return nil
				},
			}
			defer p.close()
			drain, idle := presenterMailbox(t, p)
			// Use a private pipe's read handle in place of a texture. A one-byte
			// write probes ownership without querying a potentially reused handle.
			send := func(id uint64) syscall.Handle {
				t.Helper()
				var r, w syscall.Handle
				if err := syscall.CreatePipe(&r, &w, nil, 0); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { syscall.CloseHandle(w) })
				p.deliver(liveFrame{handle: uintptr(r), textureID: id, w: 2, h: 2}, nil)
				return w
			}
			check := func(w syscall.Handle, open bool) {
				t.Helper()
				if _, err := syscall.Write(w, []byte{1}); (err == nil) != open {
					t.Fatalf("want open=%v, write error=%v", open, err)
				}
			}
			p.setMinimized(true)
			first := send(1)
			latest := send(2)
			check(first, false)
			check(latest, true)
			idle()
			p.setMinimized(false)
			drain(true)
			defer owned.release()
			if owned.textureID != 2 {
				t.Fatal("restore did not transfer the last handle")
			}
			p.setMinimized(true)
			parked := send(3)
			check(parked, true)
			idle()
			switch stop {
			case "disconnect":
				p.update(func(m *liveSessionModel) { m.ended = true })
				drain(false)
			case "close":
				p.close()
			case "close during restore":
				p.setMinimized(false)
				p.close()
				drain(false) // a late restore cannot reclaim the released handle
			}
			check(parked, false)
			p.setMinimized(false)
			check(send(4), false)
			check(latest, true) // already transferred to the UI, not the presenter
			idle()
			if submitted, _ := p.frameCounts(); ended != (stop == "disconnect") || submitted != 1 {
				t.Fatalf("ended=%v, submitted=%d", ended, submitted)
			}
		})
	}
}

func TestPresenterRestoreRacesDelivery(t *testing.T) {
	q := make(chan func(), 1)
	var shown []byte
	p := &livePresenter{
		schedule: func(fn func()) {
			select {
			case q <- fn:
			default:
				t.Error("duplicate post during restore")
			}
		},
		apply: func(_ liveSessionModel, f liveFrame) []byte {
			old := shown
			shown = f.pix
			return old
		},
	}
	defer p.close()
	var worker sync.WaitGroup
	for i := range 128 {
		p.setMinimized(true)
		if i%2 != 0 {
			p.frame(2, 2, make([]byte, 6), nil) // older parked frame
		}
		want := byte(i + 1)
		worker.Go(func() { p.frame(2, 2, []byte{want, 0, 0, 0, 0, 0}, nil) })
		p.setMinimized(false)
		worker.Wait()
		select {
		case flush := <-q:
			flush()
		default:
			t.Fatalf("lost wakeup at restore %d", i)
		}
		if len(q) != 0 || len(shown) != 6 || shown[0] != want {
			t.Fatalf("restore %d: queue=%d, pixels=%v", i, len(q), shown)
		}
	}
}

func TestPresenterMinimizedBreaksPresentIntervals(t *testing.T) {
	p := &livePresenter{}
	now := time.Unix(1, 0)
	for _, minimized := range []bool{true, false} {
		p.presentGaps.record(now)
		p.setMinimized(minimized)
		now = now.Add(time.Minute)
		for range 21 {
			p.presentGaps.record(now)
			now = now.Add(time.Millisecond)
		}
		if _, longest := p.presentGaps.sample(); longest != time.Millisecond {
			t.Fatalf("minimized=%v: visibility change counted as a stall: %v", minimized, longest)
		}
	}
}

// Even an asynchronous window post can stall in the native wake call.
// Keep it off the decoder's OS thread. Only the notification crosses this
// channel: frames stay in pending, and flush still runs on the consumer thread.
func videoNotifications(ctx context.Context, workers *sync.WaitGroup, post func(func() bool)) func(func() bool) {
	wake := make(chan func() bool, 1)
	workers.Go(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case drain := <-wake:
				if ctx.Err() != nil {
					return
				}
				post(drain)
			}
		}
	})
	return func(drain func() bool) {
		// queued stays true until flush runs. Even if the UI drains
		// before post returns, there can be only one more wake.
		select {
		case wake <- drain:
		case <-ctx.Done():
		}
	}
}
