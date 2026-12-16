package host

import (
	"errors"
	"time"

	"opengv/internal/media"
)

// The reusable LAN listener shares these fields with its legacy UI. Take a
// snapshot under the exclusive capture lease and restore it after all workers
// exit, before admitting the next connection. Public sessions have a fresh Host.
func (h *Host) preserveVideoDefaults() func() {
	fps, kbps, ceiling := h.fps.Load(), h.bitrate.Load(), h.maxBitrate.Load()
	return func() {
		h.fps.Store(fps)
		h.bitrate.Store(kbps)
		h.maxBitrate.Store(ceiling)
	}
}

func boundedRate(want, limit int32) int32 {
	if limit > 0 {
		return min(want, limit)
	}
	return want
}

// Only the receiver’s currently selected pair can release a broker ceiling.
// Errors, an incomplete pair and unfamiliar candidate types all stay capped.
func (s *session) relayLimit() int32 {
	if s.desktop == nil || s.desktop.relayMaxKbps == 0 {
		return 0
	}
	route, err := s.desktop.peer.Route()
	if err == nil && route.ConfirmedDirect() {
		return 0
	}
	return int32(s.desktop.relayMaxKbps)
}

func (s *session) profileForRoute(limit int32) videoProfile {
	p := s.activeProfile()
	ceiling := boundedRate(s.h.maxBitrate.Load(), limit)
	if ceiling <= 0 { // an uninitialized caller may only keep/reduce its existing rate
		ceiling = boundedRate(p.kbps, limit)
	}
	if p.kbps > ceiling || s.lastRelayLimit > 0 && limit == 0 && p.kbps == s.lastRelayLimit {
		p.kbps = ceiling
	}
	return p
}

// ICE can be reselected while a native open or a live setter blocks. Check
// again before publishing or replying. A tighter limit requires a real flush/
// reopen even if the previously published profile happens to equal the cap.
// After that, the target is <= the immutable broker cap on every route.
func (s *session) commitProfile(p videoProfile, limit int32, restart func(videoProfile) bool) bool {
	if s.desktop != nil && s.desktop.relayMaxKbps != 0 && p.kbps > int32(s.desktop.relayMaxKbps) {
		if current := s.relayLimit(); current > 0 {
			p.kbps = boundedRate(p.kbps, current)
			if !restart(p) {
				return false
			}
			limit = current
		}
	}
	if limit != s.lastRelayLimit {
		s.requestedRate.Store(0)
	}
	s.lastRelayLimit = limit
	s.publishProfile(p)
	return true
}

// Tightening is a hard boundary: flush queued high-rate access units before
// encoding again. If that profile will not open, stop the stream. A failed
// optional increase on a newly direct route leaves the working profile alone.
func (s *session) refreshRoute(set, restart func(videoProfile) bool) bool {
	limit := s.relayLimit()
	p := s.profileForRoute(limit)
	if limit != s.lastRelayLimit {
		s.requestedRate.Store(0)
	}
	s.lastRelayLimit = limit
	cur := s.activeProfile()
	switch {
	case p.kbps < cur.kbps:
		if !restart(p) {
			return false
		}
		return s.commitProfile(p, limit, restart)
	case p.kbps > cur.kbps:
		if set(p) {
			return s.commitProfile(p, limit, restart)
		}
		return s.commitProfile(cur, limit, restart)
	}
	return true
}

func (s *session) encoderBoundary() {
	s.resetRepair()
	s.needsIDR, s.idrSeen = true, false
	if s.nvenc {
		s.pacing.newSource() // in-place reconfigure, not an encoder change
	} else {
		s.pacing.backendChanged()
	}
	s.resetVideoRates()
}

type openVideoEncoder func(w, h, fps, kbps int) (*media.Encoder, error)

func (s *session) openProfileEncoder(w, h int, open openVideoEncoder) error {
	limit := s.relayLimit()
	p := s.profileForRoute(limit)
	enc, err := open(w, h, int(p.fps), int(p.kbps))
	if err != nil {
		return err
	}
	if enc == nil {
		return errors.New("video encoder did not open")
	}
	s.enc, s.capW, s.capH = enc, w, h
	s.nvenc, s.nvencTried, s.fallbackDirty = false, false, false
	s.lastEncoder = ""
	s.encoderBoundary()
	if !s.commitProfile(p, limit, func(target videoProfile) bool { return s.reopenEncoder(target, false, open) }) {
		return errors.New("video encoder did not accept relay ceiling")
	}
	return nil
}

// Native MFT state is a singleton. OpenEncoder flushes/releases the old
// transform even when opening its replacement fails. Restore only for an
// optional user change, never when the old target violates a hard ceiling.
// Capture/texture, display choice, input grants and transport stay untouched.
func (s *session) reopenEncoder(p videoProfile, restore bool, open openVideoEncoder) bool {
	if s.nvenc {
		media.NvencClose()
	}
	s.nvenc, s.nvencTried, s.fallbackDirty = false, false, false
	s.lastEncoder = ""
	s.encoderBoundary()
	var err error
	s.enc, err = open(s.capW, s.capH, int(p.fps), int(p.kbps))
	if err == nil && s.enc != nil {
		return true
	}
	log.Printf("Reopen video encoder (%d fps, %d kbps): %v", p.fps, p.kbps, err)
	old := s.activeProfile()
	if restore && boundedRate(old.kbps, s.relayLimit()) == old.kbps {
		s.enc, err = open(s.capW, s.capH, int(old.fps), int(old.kbps))
		if err != nil {
			log.Printf("Restore video encoder (%d fps, %d kbps): %v", old.fps, old.kbps, err)
		}
	}
	return false
}

func (s *session) restartAtLimit(p videoProfile) bool {
	return s.reopenEncoder(p, false, s.profileOpener())
}

// Video worker only. NVENC does not support changing GOP structure with
// nvEncReconfigureEncoder. Reopening renegotiates MF types, timestamps and
// GOP and lets the existing NV12 path select NVENC again on its next frame.
func (s *session) configureEncoder(p videoProfile) bool {
	if s.enc == nil || p.fps <= 0 || p.kbps <= 0 {
		return false
	}
	old := s.activeProfile()
	if old == p {
		return true
	}
	if p.fps != old.fps || p.kbps < old.kbps && s.desktop != nil && s.desktop.relayMaxKbps > 0 {
		return s.reopenEncoder(p, true, s.profileOpener())
	}
	if !s.nvenc {
		if s.enc.SetBitrate(int(p.kbps)) {
			return true
		}
		// Some transforms expose bitrate only through their media type. Reopen
		// and verify it rather than claiming a failed live property took effect.
		return s.reopenEncoder(p, true, s.profileOpener())
	}
	if !media.NvencBitrate(int(p.kbps)) {
		return false
	}
	s.fallbackDirty = !s.enc.SetBitrate(int(p.kbps))
	s.encoderBoundary() // resetEncoder + forceIDR invalidated the NVENC timing ledger
	return true
}

// reserve schedules the next *capture attempt*, not the next emitted picture.
// Stable work is deducted from the interval. A stall resets the deadline;
// no accumulated credit can burst out stale frames or spin on buffered input.
type captureCadence struct {
	next time.Time
	fps  int32
}

func (c *captureCadence) reserve(now time.Time, fps int32) time.Duration {
	if fps <= 0 || fps > 240 {
		fps = 60
	}
	if c.fps != fps || !now.Before(c.next) {
		c.fps, c.next = fps, now
	}
	d := c.next.Sub(now)
	c.next = c.next.Add(time.Second / time.Duration(fps))
	return d
}

func (s *session) profileOpener() openVideoEncoder {
	if s.h.webInvite {
		return media.OpenBrowserEncoder
	}
	return media.OpenEncoder
}
