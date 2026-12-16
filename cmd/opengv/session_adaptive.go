package main

import (
	"slices"
	"time"

	"opengv/internal/desktopcore"
	"opengv/internal/proto"
)

const (
	qualityRTTElevated  = 80 * time.Millisecond
	qualityRTTHigh      = 140 * time.Millisecond
	qualityLossElevated = 15 // incomplete frames per thousand
	qualityLossHigh     = 50
)

type qualitySample struct {
	fps, kbps, ms float64
	presentFPS    float64 // distinct DXGI pictures; zero means unavailable
	loss          uint32
	lossPending   bool
	rtt           time.Duration
	fresh         bool
	drops         uint64
	readbackBusy  bool
}
type adaptiveQuality struct {
	topFPS, topRate       int32
	initialRelay          bool
	bad, good             int
	next                  time.Time
	route                 initialQualityRoute
	lastRTT, jitter, base time.Duration
	throughput            float64
	severe                int
	lastPressure          time.Time
	displayBad            int
	displayHold           time.Time
	displayRetry          presentationRetry
}

// A 30 fps renderer can look completely healthy after a 60 -> 30 cut.
// Probe the higher tier again, but learn from an unsuccessful probe.
// Only the failed cadence is delayed. The bitrate can recover normally.
type presentationRetry struct {
	fps   int32
	wait  time.Duration
	after time.Time
	good  int
}

func (r *presentationRetry) failed(now time.Time, fps int32) {
	wait := 20 * time.Second
	if r.fps == fps {
		wait = min(5*time.Minute, max(90*time.Second, 2*r.wait))
	}
	*r = presentationRetry{fps: fps, wait: wait, after: now.Add(wait)}
}

func (r *presentationRetry) observe(fps int32, target, presented float64) {
	if r.fps == 0 {
		return
	}
	if fps < r.fps || target == 0 || presented < target*.85 {
		r.good = 0
		return
	}
	r.good++
	if r.good >= 8 {
		*r = presentationRetry{}
	}
}

func (r presentationRetry) allows(now time.Time, candidate int32) bool {
	return candidate < r.fps || !now.Before(r.after)
}

// Never infer a slow renderer from fewer transmitted frames. The source
// may be almost static, the monitor may have a lower refresh rate than
// the decoder, and builds without the Present callback have no evidence.
func (p *livePresenter) displayTarget(s qualitySample) float64 {
	q := &p.model.quality
	if !q.probeReady || q.localHz < 24 || q.localHz > 1000 || p.minimized || q.displaySwitched ||
		!q.window.due.IsZero() || q.window.retarget || s.presentFPS <= 0 {
		return 0
	}
	target := float64(min(q.appliedFPS, int32(q.localHz)))
	if s.fps < target*.85 || s.fps < float64(q.appliedFPS)*.65 {
		return 0
	}
	return target
}

// Forget path-specific measurements, not the negotiated ceiling. A
// temporary relay cap must not become the new direct target.
func (a *adaptiveQuality) changePath(route initialQualityRoute) {
	// A new RTT baseline says nothing about the local renderer.
	*a = adaptiveQuality{
		topFPS: a.topFPS, topRate: a.topRate, route: route, initialRelay: a.initialRelay,
		displayHold: a.displayHold, displayRetry: a.displayRetry,
	}
	a.displayRetry.good = 0
}

func (p *livePresenter) adaptLocked(now time.Time, s qualitySample) {
	m := &p.model
	q := &m.quality
	a := &q.adaptive
	// Consecutive windows only. A pending ACK, move or missing sample
	// must break the streak even if the controller returns early.
	displayBad := a.displayBad
	a.displayBad = 0
	if !q.automatic || !q.autoDone || !p.automaticQualityAllowedLocked() || q.appliedFPS < 30 || q.applied < 1000 {
		a.bad, a.good, a.severe = 0, 0, 0
		a.displayRetry.good = 0
		return
	}
	route := classifyInitialQualityRoute(m.conn)
	if route == qualityUnknown {
		a.good, a.bad, a.severe = 0, 0, 0
		return
	}
	if route != a.route && a.topFPS != 0 {
		a.changePath(route)
		displayBad = 0
	} else if a.topFPS == 0 {
		*a = adaptiveQuality{topFPS: q.appliedFPS, topRate: q.applied, route: route, initialRelay: a.initialRelay}
	}
	// A session that started on TURN has never seen an uncapped target.
	// Derive one from the same screen/encoder evidence used at startup,
	// not the relay budget. Recovery still requires sustained good samples.
	if route == qualityDirect && a.initialRelay {
		if c := recommendInitialQuality(p.initialEvidence()); c.done && c.kbps != 0 {
			a.topFPS, a.topRate, a.initialRelay = c.fps, c.kbps, false
		}
	}
	previous := a.lastRTT
	a.observe(s)
	fps, rate := q.appliedFPS, q.applied
	// Keep transport limits separate from an advisory window change.
	// A tighter route still wins even if the monitor is being moved.
	maxFPS, maxRate := int32(proto.MaxQualityFPS), int32(proto.MaxQualityKbps)
	switch route {
	case qualityRelay:
		if q.relayPolicy < 1000 {
			a.bad, a.good, a.severe = 0, 0, 0
			return
		}
		maxFPS, maxRate = relayMaxFPS, min(relayMaxKbps, q.relayPolicy)
	case qualityDirect:
		maxFPS, maxRate = directMaxFPS, directMaxKbps
		if q.negWidth*q.negHeight > 2560*1600 {
			maxFPS = 60
		}
	}
	topFPS, topRate := min(a.topFPS, maxFPS), min(a.topRate, maxRate)
	if rate > maxRate || fps > maxFPS || !q.window.managed && (rate > topRate || fps > topFPS) {
		if p.queueQualityLocked(min(rate, topRate), min(fps, topFPS), q.color, true) {
			q.initialInFlight = true
			q.autoReason = "按当前连接路径上限调整画质"
			a.good, a.bad, a.severe = 0, 0, 0
			a.next = now.Add(5 * time.Second)
		}
		return
	}
	if now.Before(a.next) || p.applyWindowTarget(now, route) {
		return
	}
	topFPS, topRate = min(a.topFPS, maxFPS), min(a.topRate, maxRate)
	// Project the measured cost to a full cadence only if the source
	// actually supplies at least half of it. Even a sparse stream can
	// saturate the decoder, so still count measured work over 900 ms/s.
	decodeBusy := !p.minimized && s.fps >= 10 && s.ms*float64(fps) > 900 &&
		(s.fps >= float64(fps)*.5 || s.ms*s.fps > 900)
	busy := s.drops > 0 || s.readbackBusy || decodeBusy
	loaded := s.fps >= 10 && a.throughput >= float64(rate)*.35
	queued := s.fresh && s.rtt-a.base >= 35*time.Millisecond
	unstable := a.jitter >= 18*time.Millisecond && (s.rtt-previous).Abs() >= 12*time.Millisecond
	network := s.loss >= qualityLossElevated || loaded && s.fresh && (s.rtt >= qualityRTTHigh || unstable || queued)
	// Presentation alone can be the bottleneck even when every AU
	// decoded. Keep that evidence separate from loss, RTT and decoder
	// pressure. Stop at the lowest cadence rather than starving detail.
	display := p.displayTarget(s)
	a.displayRetry.observe(fps, display, s.presentFPS)
	cutDisplay := false
	if !busy && !network && !s.lossPending && display > 0 && s.presentFPS < display*.70 {
		a.bad, a.good, a.severe = 0, 0, 0
		if fps <= 30 {
			return
		}
		if displayBad < 2 {
			a.displayBad = displayBad + 1
			return
		}
		cutDisplay = true
	}
	// A short interval can be part of a larger loss sample. It is not
	// proof of recovery; it must not erase the previous loss observation.
	if s.lossPending && !busy && !network {
		a.good = 0
		if now.Sub(a.lastPressure) > 3500*time.Millisecond {
			a.bad, a.severe = 0, 0
		}
		return
	}
	if s.loss >= qualityLossHigh || network && queued && s.rtt >= a.base+45*time.Millisecond && a.throughput < float64(rate)*.7 {
		a.severe++
	} else {
		a.severe = 0
	}
	// A move cannot erase congestion evidence, but don't raise a target
	// while its display limit is uncertain.
	canRecover := !p.minimized && !q.displaySwitched && q.window.due.IsZero() && (!q.window.retarget || route == qualityRelay) &&
		(!q.probeReady || qualityRefreshTier(q.localHz) != 0)
	// Rebuilding the bitrate without raising cadence does not prove
	// the renderer can now sustain an earlier, higher frame rate.
	if !a.displayHold.IsZero() || fps < a.displayRetry.fps {
		canRecover = canRecover && !now.Before(a.displayHold) && display > 0 && s.presentFPS >= display*.85
	}
	switch {
	case busy || network || cutDisplay:
		a.lastPressure = now
		a.good = 0
		a.bad++
		if !cutDisplay && a.bad < 3 && a.severe < 2 {
			return
		}
		// On a constrained link trade one cadence tier for more bits per
		// picture, or leave extra bandwidth headroom to sustain cadence.
		// Neither policy can skip the decoder cut or soften the loss budget.
		if busy || cutDisplay || q.policy == policyQuality {
			for _, f := range slices.Backward(desktopcore.FrameRateTiers()) {
				if f < fps {
					fps = f
					break
				}
			}
		}
		if a.severe >= 2 {
			// Bound the cut even when a short outage drives goodput to zero.
			rate = max(1000, max(rate*65/100, min(rate*80/100, int32(a.throughput*.92))))
		} else if network && q.policy == policyFrameRate {
			rate = max(1000, rate*80/100)
		} else {
			rate = max(1000, rate*85/100)
		}
	case canRecover && !queued && a.jitter < 8*time.Millisecond && s.fresh && s.rtt < qualityRTTElevated && s.loss < 3 && s.fps >= float64(fps)*.65 && s.ms*float64(fps) < 650 && s.kbps >= float64(rate)*.45:
		a.bad = 0
		a.good++
		if a.good < 8 {
			return
		}
		if rate < topRate {
			rate = min(topRate, rate*115/100)
		}
		// Detail first: rebuild the bitrate budget before sharing it across
		// more frames. The final rate step can carry the FPS change too.
		if fps < topFPS && (q.policy != policyQuality || rate == topRate) {
			for _, f := range desktopcore.FrameRateTiers() {
				if f > fps {
					// Avoid bouncing between 30 and 60 when the decoder can
					// sustain 30 comfortably but cannot finish 60 in time.
					candidate := min(f, topFPS)
					if s.ms*float64(candidate) < 850 && a.displayRetry.allows(now, candidate) {
						fps = candidate
					}
					break
				}
			}
		}
	default:
		a.bad, a.good, a.severe = 0, 0, 0
		return
	}
	a.bad, a.good, a.severe = 0, 0, 0
	fps = q.clampFPS(fps)
	if (rate != q.applied || fps != q.appliedFPS) && p.queueQualityLocked(rate, fps, q.color, true) {
		q.initialInFlight = true
		q.window.adjusting = q.window.managed && route != qualityRelay && (fps > q.appliedFPS || rate > q.applied)
		a.next = now.Add(5 * time.Second)
		switch {
		case cutDisplay:
			a.displayRetry.failed(now, q.appliedFPS)
			a.displayHold = now.Add(20 * time.Second)
			q.autoReason = "本机画面呈现持续偏慢，降低帧率"
		case busy:
			q.autoReason = "解码或队列持续繁忙，降低画质"
		case network && q.policy == policyQuality && fps < q.appliedFPS:
			q.autoReason = "网络持续承压，降低帧率以保留每帧细节"
		case network && s.loss >= qualityLossElevated:
			q.autoReason = "持续丢帧，降低码率"
		case network && queued:
			q.autoReason = "链路排队延迟升高，降低码率"
		case network && unstable:
			q.autoReason = "网络抖动增大，降低码率"
		case network:
			q.autoReason = "网络持续拥塞，降低码率"
		default:
			if !a.displayHold.IsZero() {
				q.autoReason = "本机呈现恢复稳定，逐步提高画质"
				a.displayHold = time.Time{}
			} else {
				q.autoReason = "链路恢复，逐步提高画质"
			}
		}
	}
}

// RTT variation is measured between heartbeats, not individual media packets.
func (a *adaptiveQuality) observe(s qualitySample) {
	if a.throughput == 0 || s.kbps == 0 {
		a.throughput = s.kbps
	} else {
		a.throughput += (s.kbps - a.throughput) / 3
	}
	if !s.fresh || s.rtt <= 0 {
		a.lastRTT, a.jitter, a.base = 0, 0, 0
		return
	}
	if a.lastRTT > 0 {
		a.jitter += ((s.rtt - a.lastRTT).Abs() - a.jitter) / 4
	}
	a.lastRTT = s.rtt
	if a.base == 0 || s.rtt < a.base {
		a.base = s.rtt
	} else {
		a.base += (s.rtt - a.base) / 12
	}
}
