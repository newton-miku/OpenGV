package host

import (
	"time"

	"opengv/internal/media"
	"opengv/internal/proto"
)

// For a scaled stream native NV12 is already the target surface. Only
// original BGRA goes through the fallback; passing a raw-size NV12 texture
// to the encoder would register the wrong resource after a GPU failure.
type streamScaler struct {
	sourceW, sourceH, width, height int
	gpu                             bool
	cpu                             *webInviteFrames
}

// Always start from this duplication's dimensions, not the previous encoder
// or the display list. A zero tier is the original, unnegotiated LAN path.
func fitStreamCapture(w, h int, tier uint32, setOutput func(int, int) bool) (int, int, *streamScaler) {
	if tier == 0 {
		tier = proto.StreamNative
	}
	dw, dh := proto.FitStream(w, h, tier)
	if dw == 0 || dh == 0 || dw == w && dh == h {
		return dw, dh, nil
	}
	return dw, dh, &streamScaler{sourceW: w, sourceH: h, width: dw, height: dh, gpu: setOutput(dw, dh)}
}

// Check both new acquisitions and timeout loans before crediting the pacer.
// A skipped acquisition can replace LastFrame without ever passing through fit.
func (s *streamScaler) accepts(f media.Frame) bool {
	if f.P == nil || f.Len <= 0 || f.Lost || f.Timeout {
		return false
	}
	if s == nil {
		return true
	}
	if f.NV12 {
		return s.gpu && f.Len == s.width*s.height*3/2
	}
	return f.Len == s.sourceW*s.sourceH*4
}

func (s *streamScaler) fit(f media.Frame) media.Frame {
	if !s.accepts(f) {
		s.clear()
		return media.Frame{}
	}
	if f.NV12 {
		return f
	}
	// Conversion failure is sticky until capture reopen. Never accept the
	// previous registered texture again, even on a timeout or encoder restart.
	s.gpu = false
	if s.cpu == nil {
		s.cpu = &webInviteFrames{sourceW: s.sourceW, sourceH: s.sourceH, width: s.width, height: s.height,
			pixels: newInviteSamples(s.sourceW, s.sourceH, s.width, s.height, 0), scratch: make([]byte, s.width*s.height*4)}
	}
	return s.cpu.fit(f)
}

func (s *streamScaler) clear() {
	if s.cpu != nil {
		clear(s.cpu.scratch)
		s.cpu = nil
	}
}

func (s *session) supportsStreamSize() bool {
	return s.displaySwitchV1 && !s.watchOnly && s.h != nil && !s.h.webInvite
}

// Same display, same physical pointer transform. Do not call DisplayMode,
// release held inputs or change the active monitor on a stream-only switch.
func (s *session) switchStreamSize(req proto.DisplaySwitchRequest) bool {
	return s.resizeStream(req, s.reopenCapture)
}

func (s *session) streamSourceSize() (int, int) {
	if f := s.streamScale; f != nil {
		return f.sourceW, f.sourceH
	}
	return s.capW, s.capH
}

func (s *session) resizeStream(req proto.DisplaySwitchRequest, reopen func(string, int, time.Duration) bool) bool {
	if !s.supportsStreamSize() || req.ID == 0 || int(req.Index) != s.dispIdx || !proto.ValidStreamTier(req.Tier) ||
		s.devName == "" || time.Since(s.lastStreamResize) < time.Second {
		return s.replyDisplaySwitch(req.ID, proto.DisplaySwitchRejected)
	}
	previous, oldW, oldH := s.streamTier, s.capW, s.capH
	sw, sh := s.streamSourceSize()
	w, h := proto.FitStream(sw, sh, req.Tier)
	if w == 0 || h == 0 || w == oldW && h == oldH {
		return s.replyDisplaySwitch(req.ID, proto.DisplaySwitchRejected)
	}

	// Two different capture modes can fit exactly the same encoded
	// picture. Neither a resize nor a rollback may silently rebind input.
	matches := func(w, h int) bool {
		srcW, srcH := s.streamSourceSize()
		return srcW == sw && srcH == sh && s.capW == w && s.capH == h
	}
	// The native pipeline is a singleton. A failed open may already have
	// destroyed it; only an actual reopen of the old layout earns Restored.
	s.streamTier = req.Tier
	status := proto.DisplaySwitchApplied
	if !reopen(s.devName, 2, 100*time.Millisecond) || !matches(w, h) {
		s.streamTier = previous
		if s.videoStopped() || !reopen(s.devName, 5, 150*time.Millisecond) || !matches(oldW, oldH) {
			return false
		}
		status = proto.DisplaySwitchRestored
	}
	s.lastStreamResize = time.Now()
	return !s.videoStopped() && s.replyDisplaySwitch(req.ID, status)
}
