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
	p.record(17*ms, 20*ms, media.ReadbackTiming{Wait: 7 * ms, Copy: 2 * ms, Unmap: ms, Maps: 2, Busy: 1})
	for i := 1; i < 20; i++ {
		p.record(ms, 2*ms, media.ReadbackTiming{})
	}
	got := p.sample(4)
	if got.FirstFeedUS != 17000 || got.PressureDrops != 4 || got.BusyMaps != 1 || got.Maps != 2 ||
		got.Feed != (stageReading{20, 1000, 17000}) || got.Worker != (stageReading{20, 2000, 20000}) ||
		got.MapWait != (stageReading{1, 0, 7000}) || got.Copy != (stageReading{1, 0, 2000}) || got.Unmap != (stageReading{1, 0, 1000}) {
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

func TestLoopbackPipelineEviction(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var p loopbackPipeline
		p.record(5*time.Millisecond, 6*time.Millisecond, media.ReadbackTiming{})
		p.beginWorker(time.Now())
		time.Sleep(53 * time.Millisecond)
		p.eviction(time.Second, 8, 3, false)
		time.Sleep(time.Millisecond)
		p.eviction(time.Second, 11, 9, false)
		r := p.sample(1).FirstEviction
		if r == nil || r.Completed != 8 || r.Limit != 3 || r.LastFeedUS != 5000 || r.LastWorkerUS != 6000 || r.InFlightUS != 53000 {
			t.Fatalf("first eviction conflated a running worker and the last completed one: %+v", r)
		}
		p.eviction(2*time.Second, 12, 3, false)
		if e := p.sample(1).FirstEviction; e == nil || e.InFlightUS != 54000 || e.LastFeedUS != 0 {
			t.Fatalf("worker crossing sample boundary: %+v", e)
		}
		p.record(54*time.Millisecond, 54*time.Millisecond, media.ReadbackTiming{})
		p.eviction(3*time.Second, 13, 3, false)
		if e := p.sample(1).FirstEviction; e == nil || e.InFlightUS != 0 || e.LastFeedUS != 54000 {
			t.Fatalf("retained completed worker: %+v", e)
		}
	})
}

func TestLoopbackPipelinePresentation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var p loopbackPipeline
		var presents int
		onPresent := func() { presents++ }
		var parked *loopbackFrame
		parked.hook(onPresent, true)()
		if p.sample(0) != (pipelineReading{}) || presents != 1 {
			t.Fatal("non-traced frame collected")
		}
		f := &loopbackFrame{pipeline: &p, queued: time.Now(), initial: true}
		time.Sleep(time.Millisecond)
		show := f.hook(onPresent, false)
		time.Sleep(5 * time.Millisecond)
		// Submitting another image cannot change the first one's mark.
		later := &loopbackFrame{pipeline: &p, queued: time.Now()}
		shared := later.hook(onPresent, true)
		show()
		r := p.sample(0)
		if presents != 2 || r.RenderWait != (stageReading{2, 0, 1000}) || r.ToPresent != (stageReading{1, 0, 6000}) {
			t.Fatalf("incorrect callback association: %+v", r)
		}
		if r.SharedPresents != 0 || r.NV12Presents != 1 || r.PresentAgeUS != 0 {
			t.Fatal("an unpresented shared texture counted as displayed")
		}
		time.Sleep(500 * time.Millisecond)
		r = p.sample(0)
		if r.PresentAgeUS != 500000 || r.SharedPresents != 0 || r.NV12Presents != 1 || r.ToPresent.N != 0 {
			t.Fatal("lost the trailing gap or manufactured a presentation")
		}
		shared()
		r = p.sample(0)
		if r.PresentAgeUS != 0 || r.SharedPresents != 1 || r.NV12Presents != 1 || r.BootNV12Presents != 1 || presents != 3 || !expectedUHDPath(&r, true) {
			t.Fatal("incorrect path after delayed present")
		}
		later.hook(onPresent, false)()
		r = p.sample(0)
		if expectedUHDPath(&r, true) || expectedUHDPath(&r, false) {
			t.Fatal("mixed DXGI path approved after startup")
		}
		for _, shared := range []bool{true, false} {
			q := pipelineReading{PressureReadback: true}
			if shared {
				q.SharedPresents = 5
			} else {
				q.NV12Presents = 5
			}
			if expectedUHDPath(&q, shared) {
				t.Fatal("a pressure switch passed a fixed-path test")
			}
		}
		var ordered loopbackPipeline
		f.pipeline, later.pipeline = &ordered, &ordered
		later.hook(onPresent, true)()
		f.hook(onPresent, false)()
		r = ordered.sample(0)
		if r.BootNV12Presents != 0 || expectedUHDPath(&r, true) {
			t.Fatal("late initial frame exempted after a shared callback")
		}
	})
}

func TestLoopbackPipelineViewerMode(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var p loopbackPipeline
		for _, hz := range []uint32{0, 23, 1001, 60} {
			p.measureWindow(func() uint32 {
				if hz == 60 {
					time.Sleep(2*time.Second + 1)
				}
				return hz
			})
			if p.sample(0).WindowHz != 0 {
				t.Fatal("credited unknown or late display mode")
			}
		}
		p.measureWindow(func() uint32 { return 144 })
		if p.sample(0).WindowHz != 144 || p.sample(0).WindowHz != 144 {
			t.Fatal("display mode did not survive interval reset")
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
				p.elapsed(&p.render, time.Now())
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

func TestLoopbackReferenceWaitAcrossSamples(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var p loopbackPipeline
		p.reference(false) // initial IDR
		p.reference(true)
		time.Sleep(25 * time.Millisecond)
		p.reference(true)
		if got := p.sample(1); got.Skipped != 2 || got.ReferenceWaitUS != 25000 || got.PressureDrops != 1 {
			t.Fatalf("first: %+v", got)
		}
		time.Sleep(200 * time.Millisecond)
		p.reference(false)
		if got := p.sample(0); got.Skipped != 0 || got.ReferenceWaitUS != 225000 {
			t.Fatalf("crossing: %+v", got)
		}
		time.Sleep(time.Second)
		p.reference(false)
		if got := p.sample(0); got != (pipelineReading{}) {
			t.Fatalf("stale wait: %+v", got)
		}
	})
}

func TestLoopbackSparsePresentation(t *testing.T) {
	var g livePresentGaps
	at := time.Unix(1, 0)
	g.record(at)
	g.record(at.Add(430 * time.Millisecond))
	if p, m := g.sampleIntervals(true); p != 0 || m != 430*time.Millisecond {
		t.Fatalf("p95=%v max=%v", p, m)
	}
	if p, m := g.sampleIntervals(true); p != 0 || m != 0 {
		t.Fatal("repeated a gap")
	}
}
