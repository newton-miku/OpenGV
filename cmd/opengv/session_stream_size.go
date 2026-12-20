package main

import (
	"time"

	"opengv/internal/proto"
)

const (
	streamSizePoorWindows = 4
	streamSizeGoodWindows = 18
	streamSizeVotes       = 3
	streamSizeCooldown    = 12 * time.Second
)

// A preference can already fit the picture. Otherwise it only takes
// effect when the decoder commits a matching keyframe.
type streamSizeState struct {
	sources           []proto.DisplayDesc // immutable physical display list
	enabled, timedOut bool
	manual, pending   uint32 // zero means auto / no in-flight transaction
	userRequest       bool
	reapply           bool // a physical switch can expose a previously no-op manual cap
	windowW, windowH  int
	moved, next, last time.Time
	route             initialQualityRoute
	candidate         uint32
	votes, poor, good int
	constrained       bool
}

func (s *streamSizeState) source(index int) (int, int) {
	if index < 0 || index >= len(s.sources) {
		return 0, 0
	}
	d := s.sources[index]
	if !proto.ValidNV12Dimensions(d.Width, d.Height) {
		return 0, 0
	}
	return int(d.Width), int(d.Height)
}

func (s *streamSizeState) resetSamples() {
	s.candidate, s.votes, s.poor, s.good = 0, 0, 0, 0
	s.last = time.Time{}
}

func (s *streamSizeState) selectTier(tier uint32) {
	s.manual, s.reapply, s.constrained = tier, false, false
	s.resetSamples()
}

func (s *streamSizeState) finish(ok bool, now time.Time) {
	s.reapply = ok && s.pending == 0 && s.manual != 0
	if ok && s.pending != 0 {
		if s.userRequest {
			s.manual = s.pending
		}
		if s.userRequest || s.pending != 720 {
			s.constrained = false
		}
	} else if !ok && s.pending == 720 && !s.userRequest {
		// A refused downgrade never reached the constrained profile.
		// Require new pressure after the backoff, not the old decision.
		s.constrained = false
	}
	s.pending, s.userRequest = 0, false
	s.resetSamples()
	s.next = now.Add(streamSizeCooldown)
	if !ok {
		s.next = now.Add(time.Minute)
	}
}

// Called by the display worker only for an unanswered stream-size request,
// never after an applied receipt or for a physical switch. Keep the last
// confirmed preference and let ordinary display switching continue to work.
func (m *liveSessionModel) streamSizeTimedOut() {
	if m.stream.pending == 0 {
		return
	}
	m.stream.finish(false, time.Now())
	m.stream.enabled, m.stream.timedOut = false, true
	m.displaySettled("对端未响应，本次会话不再调整传输分辨率")
}

// Resolution switches reuse the display worker, but NOT its physical input
// barrier. An automatic resize during a held movement key must not release it.
func (p *livePresenter) queueStreamSizeLocked(tier uint32, manual bool) bool {
	m := &p.model
	s := &m.stream
	if p.closed || m.ended || !m.videoReady || !s.enabled || s.timedOut || !m.displaySwitchV1 || !m.quality.authorized ||
		m.displayBusy || s.pending != 0 || m.displayIndex < 0 || m.displayIndex >= len(m.displays) {
		return false
	}
	if manual && tier == 0 {
		if s.manual != 0 {
			s.selectTier(0)
			s.next = time.Time{}
		}
		return true
	}
	w, h := s.source(m.displayIndex)
	dw, dh := proto.FitStream(w, h, tier)
	if dw == 0 {
		return false
	}
	if dw == p.frameW && dh == p.frameH {
		if manual {
			s.selectTier(tier)
		}
		return manual
	}
	if q := &m.quality; q.busy() || q.deferredManual != nil || q.savedPending && q.supported {
		return false
	}
	select {
	case p.displayRequests <- m.displayIndex:
		s.pending, s.userRequest = tier, manual
		s.reapply = false
		s.resetSamples()
		m.quality.pendingSource = qualitySourceReport{}
		m.displayNotice, m.displayNoticeUntil = "正在调整传输分辨率…", time.Time{}
		return true
	default:
		return false
	}
}

func (p *livePresenter) requestStreamSize(tier uint32) {
	p.update(func(m *liveSessionModel) {
		if !p.queueStreamSizeLocked(tier, true) && !m.ended && !m.displayBusy && m.stream.pending == 0 {
			m.displaySettled("传输分辨率暂时无法调整")
		}
	})
}

// For a contained image the first edge to touch the viewport is limiting.
// Compare against the actual fitted tier, not a hypothetical 16:9 window:
// a 1080x1920 portrait and a 1920x802 ultrawide can both need 1080P.
func (s *streamSizeState) windowTier(index, frameW, frameH int) uint32 {
	sw, sh := s.source(index)
	if sw == 0 || s.windowW <= 0 || s.windowH <= 0 {
		return 0
	}
	for _, tier := range [...]uint32{720, 1080, 1440, 2160} {
		w, h := proto.FitStream(sw, sh, tier)
		if w == sw && h == sh {
			return proto.StreamNative
		}
		// Leave some detail headroom at the public starting size, even
		// with a toolbar in a 1280x720 window. Keep a 5% dead band so a
		// few pixels of border or DPI rounding don't reverse a switch.
		percent := 100
		if tier == 720 {
			percent = 90
		}
		if frameW <= w && frameH <= h && !(tier == 720 && s.constrained) {
			percent += 5
		}
		if s.windowW <= w*percent/100 || s.windowH <= h*percent/100 {
			return tier
		}
	}
	return proto.StreamNative
}

// Loss and local pressure belong to this video window; only a new pong
// measures delay. Neither an idle desktop nor an unfinished loss window
// proves recovery. Charge decode time at the actual or supplied cadence.
func (s *streamSizeState) observe(q *liveQualityState, sample qualitySample) {
	active := sample.fps >= 10 && sample.kbps >= max(250, float64(q.applied)*.35)
	cadence := max(sample.fps, float64(q.appliedFPS))
	busy := sample.fps >= 10 && sample.ms*cadence > 900 &&
		(sample.fps >= cadence*.5 || sample.ms*sample.fps > 900)
	switch {
	case busy || sample.readbackBusy || sample.drops != 0 ||
		!sample.lossPending && sample.loss >= qualityLossElevated ||
		active && sample.fresh && sample.rtt >= qualityRTTHigh:
		s.good, s.poor = 0, min(s.poor+1, streamSizePoorWindows)
	case active && sample.fresh && sample.rtt >= 0 && sample.rtt < qualityRTTElevated &&
		!sample.lossPending && sample.loss < 3 && sample.kbps >= float64(q.applied)*.45 &&
		sample.fps >= cadence*.65 && sample.ms*cadence < 650:
		s.poor, s.good = 0, min(s.good+1, streamSizeGoodWindows)
	default:
		s.poor, s.good = 0, 0
	}
}

// A pressure cap, unlike a small-window fit, requires sustained recovery.
// Don't latch it merely for voting: the route may change before we send.
func (p *livePresenter) streamSizeTarget(route initialQualityRoute, sample qualitySample) (tier uint32, limited bool) {
	m := &p.model
	s, q := &m.stream, &m.quality
	s.observe(q, sample)
	if !sample.fresh && s.poor == 0 {
		return 0, false
	}
	if s.poor >= streamSizePoorWindows || route == qualityRelay && q.relayPolicy > 0 && q.relayPolicy < 4000 {
		s.good = 0
		return 720, true
	}
	if s.constrained && s.good < streamSizeGoodWindows {
		return 720, true
	}
	if s.poor != 0 {
		return 0, false // don't promote on the first few bad samples
	}
	tier = s.windowTier(m.displayIndex, p.frameW, p.frameH)
	if tier == 0 || tier == 720 || tier == 1080 || route == qualityLAN {
		return tier, false
	}
	if route == qualityDirect && !s.constrained && q.policy != policyFrameRate {
		// 1080p60 starts at 7500 kbps. Don't require the future 2K
		// profile before requesting the pixels, or drop back during its
		// bitrate ramp. Recovery from 720p goes via 1080p first.
		sw, sh := s.source(m.displayIndex)
		w, h := proto.FitStream(sw, sh, 1440)
		if p.frameW == w && p.frameH == h ||
			s.good >= streamSizeGoodWindows && q.applied >= 7500 &&
				q.appliedFPS >= 30 && q.appliedFPS <= directMaxFPS && sample.ms*max(sample.fps, float64(q.appliedFPS)) < 500 {
			return 1440, false
		}
	}
	return 1080, false
}

func (p *livePresenter) autoStreamSizeLocked(now time.Time, sample qualitySample) {
	m := &p.model
	s, q := &m.stream, &m.quality
	if p.closed || !s.enabled || s.timedOut || !m.displaySwitchV1 || p.minimized || m.displayBusy || s.pending != 0 ||
		p.displayRequests == nil || len(p.displayRequests) != 0 || !q.authorized || !m.videoReady || m.ended ||
		q.busy() || q.savedPending && q.supported || q.deferredManual != nil {
		s.resetSamples()
		return
	}
	sw, sh := s.source(m.displayIndex)
	if sw == 0 || p.frameW <= 0 || p.frameH <= 0 {
		s.resetSamples()
		return
	}
	if s.manual != 0 {
		if s.reapply {
			// The host may have kept a different cap on a smaller monitor
			// where both choices produced the same picture.
			p.queueStreamSizeLocked(s.manual, true)
		}
		return
	}
	route := classifyInitialQualityRoute(m.conn)
	if route == qualityUnknown || now.Sub(s.moved) < qualityWindowSettle || now.Before(s.next) {
		s.resetSamples()
		return
	}
	if route != s.route || s.moved.After(s.last) || now.Sub(s.last) > 2*time.Second {
		s.resetSamples()
		s.route = route
	}
	// A delayed heartbeat and its catch-up tick count only once.
	if !s.last.IsZero() && now.Sub(s.last) < 750*time.Millisecond {
		return
	}
	s.last = now
	tier, limited := p.streamSizeTarget(route, sample)
	w, h := proto.FitStream(sw, sh, tier)
	if w == p.frameW && h == p.frameH {
		// No frame commit follows a no-op. Settle the pressure state
		// here too, e.g. when recovery still fits a small window.
		if s.constrained && !limited {
			s.good = 0
		}
		s.constrained = limited
		tier = 0
	} else if w == 0 || (w > p.frameW || h > p.frameH) &&
		(sample.lossPending || sample.loss >= 3 || sample.rtt < 0 || sample.rtt >= qualityRTTElevated) {
		tier = 0
	}
	if tier == 0 || tier != s.candidate {
		s.candidate, s.votes = tier, 0
	}
	if tier == 0 {
		return
	}
	s.votes++
	if s.votes >= streamSizeVotes || s.poor >= streamSizePoorWindows || s.constrained && s.good >= streamSizeGoodWindows {
		if p.queueStreamSizeLocked(tier, false) && limited {
			s.constrained = true
		}
		s.votes = 0
	}
}
