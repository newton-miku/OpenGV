package main

import (
	"slices"
	"sync"
	"time"

	"opengv/internal/frameclock"
	"opengv/internal/media"
)

// Session-local, allocated only for explicit, authorized loopback probes.
// All durations are CPU wall time. Map and native copy are INSIDE Feed;
// the worker also drains and hands off the output before starting another AU.
type loopbackPipeline struct {
	clock                                                        frameclock.Clock
	mu                                                           sync.Mutex
	feed, worker, mapping, copy, unmap, handoff, render, present liveTimeWindow
	first                                                        bool
	waitIDR                                                      time.Time
	inFlight                                                     time.Time // worker started this AU, not yet recorded
	lastPresent                                                  time.Time
	sharedPresents, nv12Presents                                 uint64
	bootNV12Presents                                             uint64
	windowHz                                                     uint32
	interval                                                     pipelineReading
}

type pipelineReading struct {
	FirstFeedUS                                                        int64
	Maps, BusyMaps, IDRRequests                                        uint32
	Skipped, Throttled                                                 uint32
	ReferenceWaitUS                                                    int64
	Repair                                                             string `json:",omitempty"`
	RepairAgeUS, RepairRTTUS                                           int64  `json:",omitempty"`
	PressureDrops                                                      uint64
	PressureReadback                                                   bool           `json:",omitempty"`
	FirstEviction                                                      *queueEviction `json:",omitempty"`
	SharedPresents, NV12Presents                                       uint64         // cumulative, DXGI callbacks only
	BootNV12Presents                                                   uint64         // subset: the one unshared initial image
	WindowHz                                                           uint32         // fixed viewer mode, not estimated from observed FPS
	PresentAgeUS                                                       int64          // age of the last actual picture at sampling
	SpikeDepth                                                         int            `json:",omitempty"` // observed above the ordinary forced-readback limit
	SharedDepth                                                        int            `json:",omitempty"` // observed above the ordinary shared FIFO limit
	Feed, Worker, MapWait, Copy, Unmap, Handoff, RenderWait, ToPresent stageReading
}

type queueEviction struct {
	AtMS, LastFeedUS, LastWorkerUS int64
	InFlightUS                     int64 `json:",omitempty"`
	Completed                      uint64
	Limit                          int
	Warm                           bool
}

func (p *loopbackPipeline) beginWorker(start time.Time) {
	p.mu.Lock()
	p.inFlight = start
	p.mu.Unlock()
}

// Only the fixed-window loopback fixture needs this extra sample. Use the
// actual viewer HWND even when automatic quality selection is disabled.
// Don't stall a production call or infer a display rate from the video.
func (p *loopbackPipeline) measureWindow(read func() uint32) {
	start := time.Now()
	hz := read()
	if hz >= 24 && hz <= 1000 && time.Since(start) <= 2*time.Second {
		p.mu.Lock()
		p.windowHz = hz
		p.mu.Unlock()
	}
}

// The pipeline exists only for explicitly enabled loopbacks. Distinguish
// an eviction during first-picture setup from one after the queue shrank.
func (p *loopbackPipeline) eviction(at time.Duration, completed uint64, limit int, warming bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.interval.FirstEviction != nil {
		return
	}
	r := &queueEviction{AtMS: at.Milliseconds(), Completed: completed, Limit: limit, Warm: warming}
	if !p.inFlight.IsZero() {
		r.InFlightUS = max(0, p.clock.Now().Sub(p.inFlight).Microseconds())
	}
	if p.feed.count != 0 {
		i := (p.feed.next + len(p.feed.values) - 1) % len(p.feed.values)
		r.LastFeedUS = p.feed.values[i].Microseconds()
		r.LastWorkerUS = p.worker.values[i].Microseconds()
	}
	p.interval.FirstEviction = r
}

// Measure only actual Order rejections up to the next accepted IDR. This
// is local reference starvation, not network loss or display latency.
func (p *loopbackPipeline) reference(rejected bool) {
	now := p.clock.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	if rejected {
		p.interval.Skipped++
		if p.waitIDR.IsZero() {
			p.waitIDR = now
		}
	}
	if !p.waitIDR.IsZero() {
		p.interval.ReferenceWaitUS = max(p.interval.ReferenceWaitUS, now.Sub(p.waitIDR).Microseconds())
		if !rejected {
			p.waitIDR = time.Time{}
		}
	}
}

type stageReading struct {
	N            int
	P95US, MaxUS int64
}

func (p *loopbackPipeline) record(feed, worker time.Duration, native media.ReadbackTiming) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.inFlight = time.Time{}
	if !p.first {
		p.first = true
		p.interval.FirstFeedUS = feed.Microseconds()
	}
	p.feed.push(feed)
	p.worker.push(worker)
	if native.Maps != 0 {
		p.interval.Maps += native.Maps
		p.interval.BusyMaps += native.Busy
		p.mapping.push(native.Wait)
		p.copy.push(native.Copy)
		p.unmap.push(native.Unmap)
	}
}

func (p *loopbackPipeline) elapsed(w *liveTimeWindow, from time.Time) {
	d := p.clock.Now().Sub(from)
	if d >= 0 {
		p.mu.Lock()
		w.push(d)
		p.mu.Unlock()
	}
}

func (p *loopbackPipeline) sample(pressure uint64) pipelineReading {
	var windows [8]liveTimeWindow
	p.mu.Lock()
	r := p.interval
	r.SharedPresents, r.NV12Presents = p.sharedPresents, p.nv12Presents
	r.BootNV12Presents, r.WindowHz = p.bootNV12Presents, p.windowHz
	if !p.lastPresent.IsZero() {
		r.PresentAgeUS = max(0, p.clock.Now().Sub(p.lastPresent).Microseconds())
	}
	p.interval = pipelineReading{}
	for i, w := range [...]*liveTimeWindow{&p.feed, &p.worker, &p.mapping, &p.copy, &p.unmap, &p.handoff, &p.render, &p.present} {
		windows[i].count = len(w.take(windows[i].values[:]))
	}
	p.mu.Unlock()
	r.PressureDrops = pressure
	for i, dst := range [...]*stageReading{&r.Feed, &r.Worker, &r.MapWait, &r.Copy, &r.Unmap, &r.Handoff, &r.RenderWait, &r.ToPresent} {
		w := &windows[i]
		v := w.values[:w.count]
		if len(v) > 0 {
			// Retain a sparse cold-start maximum even without a credible P95.
			p95, _ := liveTimePercentile(v)
			*dst = stageReading{len(v), p95.Microseconds(), slices.Max(v).Microseconds()}
		}
	}
	return r
}

// The native renderer binds a callback to one immutable image. Do not associate
// the latest submission with an earlier DXGI event or retain its pixels.
type loopbackFrame struct {
	pipeline *loopbackPipeline
	queued   time.Time
	initial  bool
}

func (f *loopbackFrame) hook(presented func(), shared bool) func() {
	if f == nil {
		return presented
	}
	p := f.pipeline
	p.elapsed(&p.render, f.queued)
	return func() {
		// Classify the immutable image that actually presented. An import
		// failure followed by NV12 must never count as a shared presentation.
		now := p.clock.Now()
		p.mu.Lock()
		if !now.Before(p.lastPresent) {
			p.lastPresent = now
		}
		if d := now.Sub(f.queued); d >= 0 {
			p.present.push(d)
		}
		if shared {
			p.sharedPresents++
		} else {
			if f.initial && p.sharedPresents == 0 && p.nv12Presents == 0 {
				p.bootNV12Presents++
			}
			p.nv12Presents++
		}
		p.mu.Unlock()
		presented()
	}
}
