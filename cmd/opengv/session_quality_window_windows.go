package main

import (
	"fmt"
	"time"
)

// Geometry events are cheap invalidations. Only an automatic controller
// with a decoded picture may sample its own HWND. No timers run per move.
const qualityWindowSettle = 750 * time.Millisecond

type qualityWindowProbe struct {
	epoch             uint64
	due               time.Time
	candidate         int32 // a second matching tier is required after startup
	failures          int
	fromHz            uint32
	retarget, managed bool // stable change pending, then local ceiling in effect
	adjusting         bool // a window-driven request must respect a lower host ACK
	newSource         bool // first confirmed report for a new remote display
}

func (w *qualityWindowProbe) invalidate() {
	w.epoch++
	w.due = time.Now().Add(qualityWindowSettle)
	w.candidate, w.failures = 0, 0
}

func (p *livePresenter) invalidateQualityWindow() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.invalidateQualityWindowLocked()
}

func (p *livePresenter) invalidateQualityWindowLocked() {
	q := &p.model.quality
	if p.closed || p.model.ended {
		return
	}
	// Resize, DPI/monitor changes and even a minimize/restore between
	// heartbeats invalidate any partially collected size recommendation.
	p.model.stream.resetSamples()
	if !q.probeReady && !q.probeStarted && q.window.due.IsZero() {
		return // no cached or in-flight reading to invalidate
	}
	q.window.invalidate()
	if !q.autoDone {
		q.probeReady = false // don't use the old screen if capabilities arrive late
	}
}

func (p *livePresenter) needsWindowProbeLocked() bool {
	q := &p.model.quality
	if p.minimized || !q.automatic || !p.automaticQualityAllowedLocked() ||
		time.Now().Before(q.window.due) {
		return false
	}
	if !q.autoDone {
		return !q.probeReady || !q.window.due.IsZero()
	}
	return !q.displaySwitched && !q.window.due.IsZero()
}

// Recheck on the worker. An uninterruptible mode query must not block
// the UI, delay heartbeats, hold up shutdown or pile up background work.
func (p *livePresenter) scheduleWindowProbe() {
	p.mu.Lock()
	due := !p.model.quality.probeStarted && p.needsWindowProbeLocked()
	p.mu.Unlock()
	if due {
		go p.probeQualityWindow()
	}
}

func (p *livePresenter) probeQualityWindow() {
	p.mu.Lock()
	q := &p.model.quality
	if q.probeStarted {
		p.mu.Unlock()
		return
	}
	for p.needsWindowProbeLocked() {
		q.probeStarted = true
		epoch, id, read, start := q.window.epoch, q.nextID, p.readWindowHz, time.Now()
		p.mu.Unlock()
		var hz uint32
		if read != nil {
			hz = read()
		}
		p.mu.Lock()
		if !p.needsWindowProbeLocked() || epoch != q.window.epoch {
			break
		}
		if id != q.nextID {
			continue // manual ACK and auto resume raced a mode read
		}
		if time.Since(start) > 2*time.Second {
			hz = 0 // late OS result: retry without promoting a stale mode
		}
		q.probeStarted = false
		q.observeWindowHz(hz)
		p.tryInitialQualityLocked()
		p.afterChangeLocked()
		return
	}
	q.probeStarted = false
	p.mu.Unlock()
}

// A failed initial read still admits the conservative startup choice.
// Once a display is known, a transient zero must never displace it.
func (q *liveQualityState) observeWindowHz(hz uint32) {
	w := &q.window
	tier := qualityRefreshTier(hz)
	w.due = time.Time{}
	if tier < 0 {
		w.candidate = 0
		if !q.probeReady {
			q.localHz, q.probeReady = 0, true
		}
		if w.failures < 3 {
			w.failures++
			w.due = time.Now().Add(time.Second << (w.failures - 1))
		}
		return
	}
	w.failures = 0
	if q.autoDone && tier != qualityRefreshTier(q.localHz) {
		// A real sub-30 Hz mode is not a selectable streaming tier.
		if tier == 0 {
			q.localHz = hz
			q.autoReason = "屏幕刷新率低于 30 Hz，沿用被控端"
			w.candidate, w.retarget = 0, false
			return
		}
		if w.candidate != tier {
			w.candidate, w.due = tier, time.Now().Add(qualityWindowSettle)
			return
		}
		if !w.retarget {
			w.fromHz = q.localHz
		}
		w.retarget = w.newSource || tier != qualityRefreshTier(w.fromHz)
		q.adaptive.good = 0
		q.adaptive.displayBad, q.adaptive.displayHold, q.adaptive.displayRetry = 0, time.Time{}, presentationRetry{}
	}
	w.candidate = 0
	q.localHz, q.probeReady = hz, true
}

// A route change has its own hard budget. Never store a TURN limit as
// the new direct target, or infer remote Hz after a remote display switch.
func (p *livePresenter) applyWindowTarget(now time.Time, route initialQualityRoute) bool {
	q := &p.model.quality
	a, w := &q.adaptive, &q.window
	if !w.retarget || !w.due.IsZero() || p.minimized || q.displaySwitched || !q.probeReady ||
		route == qualityRelay && !w.newSource || route == qualityUnknown ||
		q.peerHz == 0 || p.frameW != q.negWidth || p.frameH != q.negHeight {
		return false
	}
	e := p.initialEvidence()
	c := recommendInitialQuality(e)
	if !c.done || c.kbps == 0 {
		return false
	}
	e.localHz = w.fromHz
	prior := recommendInitialQuality(e)
	w.retarget = false
	if w.newSource {
		// A new capture needs its own pixel budget even on TURN.
		// Recompute the uncapped target when the path becomes direct.
		w.managed = true
		a.good, a.topFPS, a.topRate = 0, c.fps, c.kbps
		a.initialRelay = route == qualityRelay
		q.autoReason = c.reason
		sent := p.lowerWindowTarget(now)
		w.newSource = w.retarget
		return sent
	}
	if c.fps == prior.fps && c.kbps == prior.kbps {
		q.autoReason = c.reason
		return false // the encoder, peer or route was already limiting FPS
	}
	a.good = 0
	if c.fps > prior.fps {
		// The old display must really have been the limiting factor.
		// A lower confirmed host target is not a license to override it.
		if a.topFPS >= prior.fps {
			a.topFPS = c.fps
			if a.topRate >= prior.kbps {
				a.topRate = c.kbps
			}
			w.managed = true
			q.autoReason = fmt.Sprintf("本机屏幕 %d Hz，网络稳定后逐步恢复至 %d fps 以内", q.localHz, a.topFPS)
		}
		return false
	}
	a.topFPS, a.topRate = min(a.topFPS, c.fps), min(a.topRate, c.kbps)
	w.managed = true
	q.autoReason = fmt.Sprintf("本机屏幕 %d Hz，自动帧率上限 %d fps", q.localHz, a.topFPS)
	return p.lowerWindowTarget(now)
}

func (p *livePresenter) lowerWindowTarget(now time.Time) bool {
	q := &p.model.quality
	a, w := &q.adaptive, &q.window
	if q.appliedFPS <= a.topFPS && q.applied <= a.topRate {
		return false
	}
	// A local recommendation is advisory. Send it once, not once per
	// heartbeat if the host declines it or the reply is lost.
	if !p.queueQualityLocked(min(q.applied, a.topRate), min(q.appliedFPS, a.topFPS), q.color, true) {
		w.retarget = true // a full mailbox did not transmit an intent
		return false
	}
	q.initialInFlight, w.adjusting = true, true
	a.next = now.Add(5 * time.Second)
	return true
}
