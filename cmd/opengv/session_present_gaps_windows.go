package main

import (
	"slices"
	"sync"
	"time"
)

// Only the DXGI hook records samples. Keep its critical section bounded:
// at 240 fps the ring has room for over two normal sampling intervals.
// The interval is between new pictures, never UI redraws, and includes
// source/network stalls. It is not the rendering time or display latency.
type livePresentGaps struct {
	mu        sync.Mutex
	last      time.Time
	intervals liveTimeWindow
}

// The owning stage synchronizes the ring and sorts a copy outside its lock.
type liveTimeWindow struct {
	values      [512]time.Duration
	next, count int
}

func (w *liveTimeWindow) push(d time.Duration) {
	w.values[w.next] = d
	w.next = (w.next + 1) % len(w.values)
	w.count = min(w.count+1, len(w.values))
}

func (w *liveTimeWindow) take(dst []time.Duration) []time.Duration {
	n := copy(dst, w.values[:w.count])
	w.next, w.count = 0, 0
	return dst[:n]
}

func (g *livePresentGaps) record(now time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.last.IsZero() {
		if now.Before(g.last) {
			return
		}
		g.intervals.push(now.Sub(g.last))
	}
	g.last = now
}

func (g *livePresentGaps) reset() {
	g.mu.Lock()
	g.last = time.Time{}
	g.intervals.count, g.intervals.next = 0, 0
	g.mu.Unlock()
}

// Preserve the inter-sample boundary gap during continuous playback, but
// never charge a return from a static desktop as a slow frame next second.
func (g *livePresentGaps) sample() (p95, longest time.Duration) {
	return g.sampleIntervals(false)
}

// A long stall can itself leave too few samples for a credible P95.
// Preserve the measured maximum in explicit synthetic diagnostics only.
func (g *livePresentGaps) sampleIntervals(sparseMax bool) (p95, longest time.Duration) {
	var buf [len(g.intervals.values)]time.Duration
	g.mu.Lock()
	intervals := g.intervals.take(buf[:])
	if len(intervals) == 0 {
		g.last = time.Time{}
	}
	g.mu.Unlock()
	if sparseMax && len(intervals) > 0 && len(intervals) < 20 {
		return 0, slices.Max(intervals)
	}
	return liveTimePercentile(intervals)
}

func liveTimePercentile(intervals []time.Duration) (p95, longest time.Duration) {
	n := len(intervals)
	if n < 20 {
		return 0, 0
	}
	slices.Sort(intervals[:n])
	return intervals[(95*n-1)/100], intervals[n-1]
}
