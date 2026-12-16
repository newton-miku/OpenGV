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
	clock                                             frameclock.Clock
	mu                                                sync.Mutex
	feed, worker, mapping, copy, handoff, ui, present liveTimeWindow
	first                                             bool
	waitIDR                                           time.Time
	interval                                          pipelineReading
}

type pipelineReading struct {
	FirstFeedUS                                             int64
	Maps, BusyMaps, IDRRequests                             uint32
	Skipped, Throttled                                      uint32
	ReferenceWaitUS                                         int64
	Repair                                                  string `json:",omitempty"`
	RepairAgeUS, RepairRTTUS                                int64  `json:",omitempty"`
	PressureDrops                                           uint64
	SpikeDepth                                              int `json:",omitempty"` // observed above the ordinary forced-readback limit
	Feed, Worker, MapWait, Copy, Handoff, UIWait, ToPresent stageReading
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
	var windows [7]liveTimeWindow
	p.mu.Lock()
	r := p.interval
	p.interval = pipelineReading{}
	for i, w := range [...]*liveTimeWindow{&p.feed, &p.worker, &p.mapping, &p.copy, &p.handoff, &p.ui, &p.present} {
		windows[i].count = len(w.take(windows[i].values[:]))
	}
	p.mu.Unlock()
	r.PressureDrops = pressure
	for i, dst := range [...]*stageReading{&r.Feed, &r.Worker, &r.MapWait, &r.Copy, &r.Handoff, &r.UIWait, &r.ToPresent} {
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

// The bridge binds a callback to one immutable image. Do not associate
// the latest submission with an earlier DXGI event or retain its pixels.
type loopbackFrame struct {
	pipeline *loopbackPipeline
	queued   time.Time
}

func (f *loopbackFrame) hook(presented func()) func() {
	if f == nil {
		return presented
	}
	p := f.pipeline
	p.elapsed(&p.ui, f.queued)
	return func() {
		p.elapsed(&p.present, f.queued)
		presented()
	}
}
