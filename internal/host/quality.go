package host

import (
	"errors"

	"opengv/internal/proto"
)

type videoProfile struct{ fps, kbps int32 }

func (s *session) activeProfile() videoProfile {
	return videoProfile{s.h.fps.Load(), s.h.bitrate.Load()}
}

func (s *session) publishProfile(p videoProfile) {
	s.h.fps.Store(p.fps)
	s.h.bitrate.Store(p.kbps)
}

// A single slot serializes all three wire generations. A competing request
// gets its own ID in the busy reply; it never overwrites the accepted request.
type qualityCommand struct {
	reply uint32
	proto.QualitySettings
}

// applyQuality accepts the original LAN request (zero keeps that axis).
// It never mutates an active native pipeline from the control worker.
func (s *session) applyQuality(fps, kbps uint32) {
	if s.watchOnly {
		return
	}
	if !proto.ValidQualityFPS(fps) {
		fps = 0
	}
	if !proto.ValidQualityKbps(kbps) {
		kbps = 0
	}
	q := &qualityCommand{proto.CtrlBitrate, proto.QualitySettings{FPS: fps, Kbps: kbps}}
	if fps == 0 && kbps == 0 || !s.qualityRequest.CompareAndSwap(nil, q) {
		_ = s.replyQuality(q, false)
	}
}

func (s *session) queueQuality(b []byte) error {
	q, err := proto.ParseQualityChange(b)
	if err != nil || q.Kbps == 0 || s.watchOnly {
		return errors.New("invalid quality request")
	}
	return s.queuePicture(&qualityCommand{proto.CtrlQualityResult, proto.QualitySettings{ID: q.ID, Kbps: q.Kbps}})
}

func (s *session) queueQualitySettings(b []byte) error {
	q, err := proto.ParseQualitySettings(b)
	if err != nil || q.Kbps == 0 || s.watchOnly {
		return errors.New("invalid quality settings request")
	}
	return s.queuePicture(&qualityCommand{proto.CtrlQualityApplied, q})
}

func (s *session) queuePicture(q *qualityCommand) error {
	if !s.qualityRequest.CompareAndSwap(nil, q) {
		return s.replyQuality(q, false)
	}
	return nil
}

func (s *session) replyQuality(q *qualityCommand, applied bool) error {
	p := s.activeProfile()
	if q.reply == proto.CtrlBitrate {
		return s.send(q.reply, proto.U32(uint32(p.kbps)))
	}
	var rate uint32 // zero is rejection on both identified protocols
	if applied {
		rate = uint32(p.kbps)
	}
	if q.reply == proto.CtrlQualityResult {
		return s.send(q.reply, (proto.QualityChange{ID: q.ID, Kbps: rate}).Marshal())
	}
	// Capture/encode is 8-bit NV12, not 4:4:4/HDR. A keep-FPS request is
	// still answered with the negotiated cadence, not an ambiguous zero.
	return s.send(q.reply, (proto.QualitySettings{ID: q.ID, Kbps: rate, FPS: uint32(p.fps), Color: proto.QualityColorStandard}).Marshal())
}

func (s *session) applyPendingQuality(set, restart func(videoProfile) bool) bool {
	q := s.qualityRequest.Load()
	if q == nil {
		return true
	}
	s.requestedRate.Store(0) // discard adaptation for the previous profile
	p := s.activeProfile()
	if q.FPS != 0 {
		p.fps = s.clampFPS(int32(q.FPS))
	}
	wantRate := int32(q.Kbps)
	if s.h.webInvite {
		limit := s.inviteTier.Settings()
		p.fps = min(p.fps, int32(limit.FPS))
		wantRate = min(wantRate, int32(limit.Kbps))
	}
	if wantRate != 0 {
		p.kbps = wantRate
	}
	limit := s.relayLimit()
	p.kbps = boundedRate(p.kbps, limit)
	applied := set(p)
	if !applied {
		p = s.activeProfile()
	}
	usable := s.commitProfile(p, limit, restart)
	if usable && applied && wantRate != 0 {
		// Keep the permitted request, not a temporary relay cap or congestion estimate.
		s.h.maxBitrate.Store(wantRate)
	}
	s.qualityRequest.Store(nil) // ready before the controller receives the reply
	if !usable && q.reply == proto.CtrlBitrate {
		return false // legacy has no rejection value; close instead of echoing a stale rate
	}
	return s.replyQuality(q, usable && applied) == nil && usable
}

// qualityHzSlack tolerates display modes that report 59/89/143 for
// 59.94/89.9/143.9 Hz, so a 60 FPS request is not clamped to 59 on such a panel.
const qualityHzSlack = 2

// clampFPS bounds a requested cadence by what this host can really run: the
// protocol ceiling and the selected display mode when it is known. The reply
// carries the applied cadence, so a controller is never told it got 240 FPS on
// a 60 Hz panel. The capture size is not a request axis: this host always
// captures native and reports the real dimensions in ServerInfo/results.
func (s *session) clampFPS(fps int32) int32 {
	if fps <= 0 {
		return fps
	}
	if fps > proto.MaxQualityFPS {
		fps = proto.MaxQualityFPS
	}
	if hz := int32(s.displayRefreshHz); hz >= proto.MinQualityFPS && fps > hz+qualityHzSlack {
		fps = hz
	}
	return fps
}
