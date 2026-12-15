package main

import "testing"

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

func TestPresenterPaintOnlyDrain(t *testing.T) {
	var pending func() bool
	var last liveSessionModel
	var pixels int
	p := &livePresenter{
		model: liveSessionModel{displays: []string{"A", "B"}},
		scheduleVideo: func(drain func() bool) {
			if pending != nil {
				t.Fatal("unbounded UI queue")
			}
			pending = drain
		},
		apply:      func(m liveSessionModel, f liveFrame) []byte { last = m; return nil },
		applyVideo: func(liveFrame, int) []byte { pixels++; return nil },
	}
	check := func(want bool) {
		t.Helper()
		if pending == nil || pending() != want {
			t.Fatalf("expected paint only: %t", want)
		}
		pending = nil
	}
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
