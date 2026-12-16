package main

import (
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"opengv/internal/media"
)

func TestLoopbackPipelineIntervals(t *testing.T) {
	const ms = time.Millisecond
	var p loopbackPipeline
	p.record(17*ms, 20*ms, media.ReadbackTiming{Wait: 7 * ms, Copy: 2 * ms, Maps: 2, Busy: 1})
	for i := 1; i < 20; i++ {
		p.record(ms, 2*ms, media.ReadbackTiming{})
	}
	got := p.sample(4)
	if got.FirstFeedUS != 17000 || got.PressureDrops != 4 || got.BusyMaps != 1 || got.Maps != 2 ||
		got.Feed != (stageReading{20, 1000, 17000}) || got.Worker != (stageReading{20, 2000, 20000}) ||
		got.MapWait != (stageReading{1, 0, 7000}) || got.Copy != (stageReading{1, 0, 2000}) {
		t.Fatalf("first sample: %+v", got)
	}
	if next := p.sample(0); next != (pipelineReading{}) {
		t.Fatalf("idle: %+v", next)
	}
	for range 530 {
		p.record(3*ms, 4*ms, media.ReadbackTiming{})
	}
	if next := p.sample(0); next.FirstFeedUS != 0 || next.Feed != (stageReading{512, 3000, 3000}) {
		t.Fatalf("ring or first-feed reset: %+v", next)
	}
}

func TestLoopbackPipelinePresentation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var p loopbackPipeline
		var presents int
		onPresent := func() { presents++ }
		var parked *loopbackFrame
		parked.hook(onPresent)()
		if p.sample(0) != (pipelineReading{}) || presents != 1 {
			t.Fatal("non-traced frame collected")
		}
		f := &loopbackFrame{&p, time.Now()}
		time.Sleep(time.Millisecond)
		show := f.hook(onPresent)
		time.Sleep(5 * time.Millisecond)
		// Submitting another image cannot change the first one's mark.
		later := &loopbackFrame{&p, time.Now()}
		_ = later.hook(onPresent)
		show()
		r := p.sample(0)
		if presents != 2 || r.UIWait != (stageReading{2, 0, 1000}) || r.ToPresent != (stageReading{1, 0, 6000}) {
			t.Fatalf("incorrect callback association: %+v", r)
		}
	})
}

func TestLoopbackPipelineConcurrent(t *testing.T) {
	var p loopbackPipeline
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			for range 512 {
				p.record(1, 2, media.ReadbackTiming{Maps: 1})
				p.elapsed(&p.ui, time.Now())
			}
		})
	}
	var total uint32
	for range 128 {
		r := p.sample(0)
		total += r.Maps
		if r.Feed.N != r.Worker.N || r.MapWait.N != r.Copy.N {
			t.Fatal("torn feed sample")
		}
	}
	wg.Wait()
	if total+p.sample(0).Maps != 3*512 {
		t.Fatal("lost counters")
	}
}
