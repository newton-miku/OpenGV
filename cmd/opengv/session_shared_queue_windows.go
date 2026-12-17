package main

import (
	"time"

	"opengv/internal/proto"
)

// A full FIFO loses the reference chain even when the driver is only
// delayed for one Feed. A healthy shared-texture decoder can drain several
// AUs in one display period. Let it use some of the startup channel for
// that one interruption. Never wait for an AU or hold back a ready picture.
const (
	sharedQueueDepth = 9
	sharedQueueLease = 50 * time.Millisecond
	sharedQueueProof = 8
	// A single driver call may straddle the deadline. Cover at most
	// one extra 60 Hz refresh plus scheduling jitter, without growing
	// the nine-slot FIFO or extending the original renewal deadline.
	sharedQueueOverrun = 18 * time.Millisecond
	// Seven arrivals fit one 50 ms lease at 144 Hz. Even when an
	// earlier burst consumed the full grant, real progress can
	// protect those references, never regrowing to the full nine.
	sharedQueueDrain = 7
)

// Worker-owned. Only elapsed deadlines are published to the receiver.
type sharedQueuePlan struct {
	period   time.Duration
	last     time.Time
	good     int
	marginal time.Duration
	rebound  bool // one fast recovery only, re-earned by a full healthy run
	verified bool // previous output was delivered in a stable visible session
	progress sharedRenderProgress
}

func (l *liveLink) uhdHardwareCandidate(server proto.ServerInfo, prefer bool) bool {
	return prefer && l.decoderReady != nil && l.gapTimer != nil && l.presenter != nil &&
		!l.started.IsZero() && l.desktop == nil && !l.videoOnly && !l.watchOnly &&
		server.FPS >= 120 && server.FPS <= 240 && uint64(server.Width)*uint64(server.Height) >= 3840*2160
}

func (l *liveLink) newSharedQueuePlan(server proto.ServerInfo, prefer bool) sharedQueuePlan {
	if !l.uhdHardwareCandidate(server, prefer) || !l.presenter.allowGPU {
		return sharedQueuePlan{}
	}
	return sharedQueuePlan{period: time.Second / time.Duration(server.FPS)}
}

func (p *sharedQueuePlan) clear(l *liveLink) {
	if p.period != 0 {
		p.progress = sharedRenderProgress{}
		p.good, p.marginal, p.rebound = 0, 0, false
		p.verified = false
		l.sharedUntil.Store(0)
		l.sharedFlight.Store(0)
		l.sharedProgress.Store(0)
	}
}

// A saturated GPU can accept shared blits for hundreds of milliseconds
// while the consumer barely runs, then block ProcessInput/Output for longer
// than the entire FIFO. Count distinct images consumed by the renderer.
// Unlike a Present hook this counter also exists in ordinary Go builds.
type sharedRenderProgress struct {
	start, last time.Time
	drawn       uint64
	outputs     int
}

func (p *sharedQueuePlan) starved(l *liveLink, arrival time.Time, queued int) bool {
	r := &p.progress
	if !p.verified || p.period <= 0 || arrival.IsZero() || queued > 1 || p.last.Before(arrival) ||
		p.last.Sub(arrival) >= sharedQueueLease || l.presenter.fallbackGPU.Load() {
		*r = sharedRenderProgress{}
		return false
	}
	drawn := l.presenter.drawn.Load()
	gap := arrival.Sub(r.last)
	if r.start.IsZero() || gap < 0 || gap > 5*p.period || drawn < r.drawn || drawn-r.drawn >= 2 {
		*r = sharedRenderProgress{start: arrival, drawn: drawn}
	}
	r.last = arrival
	r.outputs++
	// Do not infer a stall from a slow source, an inactive desktop, an
	// isolated scheduling delay or the very first surface allocation.
	elapsed := arrival.Sub(r.start)
	return r.outputs >= 24 && elapsed >= 200*time.Millisecond &&
		elapsed <= time.Duration(r.outputs)*p.period*3/2
}

// Before spawning workers, reserve just the channel slots. The decoder
// still has to claim its first valid key before the receiver can use them.
// The first negotiated HEVC/AV1 key replaces the provisional AVC decoder
// *and* creates output surfaces. At UHD this can span two 40-50 ms calls.
func (l *liveLink) prepareVideoQueue(s proto.ServerInfo, prefer bool) int {
	base := l.queueCapacity(s.FPS)
	// A forced readback decoder may also replace AVC on the first key.
	// An offer alone never enlarges its active H.264 queue.
	if !l.uhdHardwareCandidate(s, prefer) || !l.presenter.allowGPU && l.codecMask&(proto.AV1|proto.HEVC) == 0 {
		return base
	}
	l.uhdColdBase = base
	l.receiver.QueueLimit = base
	return min(16, 1+int((s.FPS+9)/10))
}

// Stop growing the initial FIFO at 112 ms. A first key can already
// have returned and its queue be rapidly shrinking at that boundary.
// Only real, recent D3D11 deliveries can finish that drain. No new
// key restarts the deadline. Steady-state leases remain independent.
func (l *liveLink) warmQueueLimit(now, until time.Time, queued, capacity int) int {
	if l.uhdColdBase > 0 {
		if l.uhdFirstKey.Load() && !l.presenter.fallbackGPU.Load() && (now.Before(until) || queued >= liveQueueDepth) {
			switch late := now.Sub(until); {
			case late < 32*time.Millisecond:
				return capacity
			case late < liveWarmupWindow+readbackDrain:
				// A modern decoder that already caught up with a proven
				// pair can still be reading back at one frame per period.
				// Keep two periods of slack while it crosses the cold
				// boundary, never past 192ms from the first packet. A
				// stopped decoder loses the grant after 40ms as usual.
				floor := liveQueueDepth
				if !l.presenter.allowGPU && l.lastReadbackMerge.Load() != nil &&
					l.readbackQueueLimit(queued) == readbackRegular {
					floor = readbackRegular + 2
				}
				if late >= liveWarmupWindow {
					return floor
				}
				last := time.Duration(l.uhdBootLast.Load())
				age := now.Sub(l.started) - last
				if last > 0 && age >= 0 && age < 20*time.Millisecond && queued < capacity {
					return max(floor, min(l.receiver.QueueLimit, queued+1))
				}
				return floor
			}
		}
		if now.Before(until) {
			return l.uhdColdBase
		}
	}
	if now.Before(until) {
		return capacity
	}
	return l.coldQueueLimit(now, until, queued, capacity)
}

// Use the actual arrival, not the time the worker was scheduled. An
// already queued AU cannot extend the full grant. Only a previous
// verified delivery can cover a smaller, time-limited drain.
func (p *sharedQueuePlan) begin(l *liveLink, start, arrival time.Time) {
	if !p.verified || l.presenter.fallbackGPU.Load() || len(l.presenter.displayRequests) != 0 {
		return
	}
	idle, age := arrival.Sub(p.last), start.Sub(arrival)
	if age < 0 || age >= sharedQueueLease || start.Before(p.last) {
		return
	}
	until := l.sharedUntil.Load()
	// When this worker actually takes another AU, the most recent output
	// can protect a smaller drain. It must start within one lease of the
	// original deadline and ends one lease after that prior output, not
	// after this AU arrived or started. No credit for waiting in the FIFO.
	last := int64(p.last.Sub(l.started))
	if until > 0 && last+int64(sharedQueueLease) > until &&
		int64(start.Sub(l.started))-until < int64(sharedQueueLease) {
		l.sharedProgress.Store(last)
	}
	if p.good == sharedQueueProof && p.marginal == 0 && idle > 0 && idle <= 2*p.period && age <= 2*p.period &&
		until == last+int64(sharedQueueLease) {
		until += int64(min(idle, p.period))
		l.sharedUntil.Store(until)
		l.sharedFlight.Store(until)
	}
}

// An isolated slow Feed or a backlog cannot renew the lease. Preserve
// its original deadline while draining, then require a new clean run.
// A failed delivery, pending refresh, mode change or CPU output revokes it.
func (p *sharedQueuePlan) completed(l *liveLink, server proto.ServerInfo, start time.Time, elapsed time.Duration, queued int, shared bool) {
	if !shared || l.presenter.fallbackGPU.Load() || len(l.presenter.displayRequests) != 0 {
		p.clear(l)
		return
	}
	finished := start.Add(elapsed)
	if finished.Before(l.started) || finished.Before(p.last) {
		p.clear(l)
		return
	}
	// Separate recent progress from throughput. Compound stalls can span
	// the end of a grant even while the worker is retiring references.
	// Such work may drain the burst but cannot renew the full grant.
	now := int64(finished.Sub(l.started))
	gap := finished.Sub(p.last)
	v := l.presenter
	checked := v.mu.TryLock()
	if checked {
		ok := !v.closed && !v.minimized && v.model.quality.authorized && v.stableStreamLocked(server)
		v.mu.Unlock()
		if !ok {
			p.clear(l)
			return
		}
	}
	p.verified = checked && elapsed >= 0 && elapsed < sharedQueueLease
	if flight := l.sharedFlight.Load(); flight != 0 {
		// Publish actual catch-up before dropping the in-flight marker.
		// A late delivery can protect a drain, never train throughput
		// or reset the original deadline. No credit for an empty FIFO.
		if checked && queued > 0 && now >= flight && now-flight < int64(sharedQueueOverrun) {
			l.sharedProgress.Store(now)
		}
		l.sharedFlight.Store(0)
	}
	if queued == 0 && l.sharedProgress.Load() != 0 {
		l.sharedProgress.Store(0)
	}
	// An empty worker that still delivered quickly after brief scheduling
	// jitter hasn't lost throughput. Never use this exception to train the
	// initial proof, or carry it through a long pause or a slow Feed.
	if gap > 2*p.period && (p.good != sharedQueueProof || queued != 0 ||
		p.marginal != 0 || elapsed >= p.period/2 || gap > min(4*p.period, sharedQueueLease/2)) {
		p.good, p.marginal = 0, 0
	}
	p.last = finished
	// A worker only just keeping up cannot repay a burst. Require at
	// least two complete drains per target period, including delivery.
	if queued > 1 || elapsed < 0 || elapsed >= p.period || p.marginal != 0 && p.marginal+elapsed >= p.period {
		p.good, p.marginal = 0, 0
		return
	}
	if elapsed >= p.period/2 {
		// An already proven path may pair a marginal Feed with the
		// immediately following drain. No renewal until *both* finish
		// within one period of work. Never use this to establish proof.
		if p.good == sharedQueueProof && p.marginal == 0 {
			p.marginal = elapsed
		} else {
			p.good, p.marginal = 0, 0
		}
		return
	}
	p.marginal = 0
	p.good = min(p.good+1, sharedQueueProof)
	// A newly cleared queue can meet a second driver stall before eight
	// more frames arrive. Only once per full proof, and only while the
	// original grant is still alive, accept four clean drains ending empty.
	full := p.good == sharedQueueProof
	if !full && (!p.rebound || p.good < sharedQueueProof/2 || queued != 0 || now >= l.sharedUntil.Load()) {
		return
	}
	// Avoid delaying decode to sample settings. A busy UI can only let
	// the existing lease expire, not issue a new one.
	if !checked {
		return
	}
	p.rebound = full
	l.sharedUntil.Store(now + int64(sharedQueueLease))
}

func (l *liveLink) sharedQueueLimit(queued int) int {
	if until := l.sharedUntil.Load(); until > 0 && !l.presenter.fallbackGPU.Load() {
		now := int64(l.frameClock.Now().Sub(l.started))
		if now >= 0 && now < until && until-now <= int64(sharedQueueLease) {
			return sharedQueueDepth
		}
		// The worker started on time with no older AU in front of it.
		// Only retain a burst already using the grant. A quiet stream,
		// a pending switch and a second stall cannot reopen the FIFO.
		if now >= until && now-until < int64(sharedQueueOverrun) && queued >= liveQueueDepth &&
			l.receiver.QueueLimit == sharedQueueDepth && l.sharedFlight.Load() == until &&
			len(l.presenter.displayRequests) == 0 {
			return sharedQueueDepth
		}
		// Never jump straight from a retiring burst to dropping its head.
		// Admit at most four extra AUs, or let an already larger queue
		// shrink. A stopped decoder expires 50 ms after its last output.
		if progress := l.sharedProgress.Load(); progress > 0 && now >= until &&
			now >= progress && now-progress < int64(sharedQueueLease) {
			drain := min(l.receiver.QueueLimit, queued+1, sharedQueueDepth)
			return max(sharedQueueDrain, drain)
		}
	}
	return liveQueueDepth
}
