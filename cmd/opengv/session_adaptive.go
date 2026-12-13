package main

import "time"

type qualitySample struct {
	fps, kbps, ms float64
	loss          uint32
	rtt           time.Duration
	fresh         bool
	drops         uint64
}
type adaptiveQuality struct {
	topFPS, topRate       int32
	bad, good             int
	next                  time.Time
	route                 initialQualityRoute
	lastRTT, jitter, base time.Duration
	throughput            float64
	severe                int
}

func (p *livePresenter) adaptLocked(now time.Time, s qualitySample) {
	m := &p.model
	q := &m.quality
	a := &q.adaptive
	if !q.automatic || !q.autoDone || !q.settings || !q.authorized || q.busy() || m.displayBusy || m.ended || q.deferredManual != nil || q.appliedFPS < 30 || q.applied < 1000 {
		a.bad, a.good, a.severe = 0, 0, 0
		return
	}
	route := classifyInitialQualityRoute(m.conn)
	if route == qualityUnknown {
		return
	}
	if a.topFPS == 0 || route != a.route {
		*a = adaptiveQuality{topFPS: q.appliedFPS, topRate: q.applied, route: route}
	}
	previous := a.lastRTT
	a.observe(s)
	if now.Before(a.next) {
		return
	}
	fps, rate := q.appliedFPS, q.applied
	if route == qualityRelay {
		if q.relayPolicy < 1000 {
			return
		}
		rate = min(rate, q.relayPolicy)
	}
	busy := s.drops > 0 || s.fps >= 10 && s.ms*float64(fps) > 900
	loaded := s.fps >= 10 && a.throughput >= float64(rate)*.35
	queued := s.fresh && s.rtt-a.base >= 35*time.Millisecond
	unstable := a.jitter >= 18*time.Millisecond && (s.rtt-previous).Abs() >= 12*time.Millisecond
	network := s.loss >= 15 || loaded && s.fresh && (s.rtt >= 140*time.Millisecond || unstable || queued)
	if s.loss >= 50 || network && queued && s.rtt >= a.base+45*time.Millisecond && a.throughput < float64(rate)*.7 {
		a.severe++
	} else {
		a.severe = 0
	}
	switch {
	case busy || network:
		a.good = 0
		a.bad++
		if a.bad < 3 && a.severe < 2 {
			return
		}
		if busy {
			for _, f := range []int32{165, 144, 120, 90, 60, 30} {
				if f < fps {
					fps = f
					break
				}
			}
		}
		if a.severe >= 2 {
			// Bound the cut even when a short outage drives goodput to zero.
			rate = max(1000, max(rate*65/100, min(rate*80/100, int32(a.throughput*.92))))
		} else {
			rate = max(1000, rate*85/100)
		}
	case !queued && a.jitter < 8*time.Millisecond && s.fresh && s.rtt < 80*time.Millisecond && s.loss < 3 && s.fps >= float64(fps)*.65 && s.ms*float64(fps) < 650 && s.kbps >= float64(rate)*.45:
		a.bad = 0
		a.good++
		if a.good < 8 {
			return
		}
		if fps < a.topFPS {
			for _, f := range []int32{30, 60, 90, 120, 144, 165, 240} {
				if f > fps {
					fps = min(f, a.topFPS)
					break
				}
			}
		}
		if rate < a.topRate {
			rate = min(a.topRate, rate*115/100)
		}
	default:
		a.bad, a.good, a.severe = 0, 0, 0
		return
	}
	a.bad, a.good, a.severe = 0, 0, 0
	if route == qualityRelay {
		rate = min(rate, q.relayPolicy)
	}
	fps = q.clampFPS(fps)
	if (rate != q.applied || fps != q.appliedFPS) && p.queueQualityLocked(rate, fps, q.color, true) {
		q.initialInFlight = true
		a.next = now.Add(5 * time.Second)
		switch {
		case busy:
			q.autoReason = "解码或队列持续繁忙，降低画质"
		case network:
			q.autoReason = "网络持续拥塞，降低码率"
		default:
			q.autoReason = "链路恢复，逐步提高画质"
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
