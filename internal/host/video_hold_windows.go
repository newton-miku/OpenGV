package host

import "time"

// The 10-second wall timer is a recovery backstop, independent of the
// encoder GOP. Replacing an already refined still with a one-frame-budget
// IDR can make it visibly worse and trigger another burst of P pictures.
// Only extend the backstop for verified exact repaints on an interactive
// LAN path with tail reporting and negotiated repair. Requests, new pixels
// and the hardware GOP are unaffected. The clock always runs from lastIDR.
func (s *session) periodicKeyDue(now, lastIDR time.Time, d frameDamage, input bool) bool {
	age := now.Sub(lastIDR)
	if age < periodicKey {
		return false
	}
	if age >= repaintKeyMax || input || !d.identical || !s.nvenc || !s.pacing.repeating(now) {
		return true
	}
	return s.repair == nil || !s.allowVideoTail() || s.videoTailV1 == 0
}

// videoInteraction consumes the admitted input pulse even on a timeout. Only
// frames eligible for coalescing need to check for a longer, silent hold.
func (s *session) videoInteraction(damage frameDamage) bool {
	if s.videoInput.Swap(false) {
		return true
	}
	r := damage.tiny
	if !damage.identical && (r[0] < 0 || r[1] < 0 || r[2] <= r[0] || r[3] <= r[1]) {
		return false
	}

	// Match the input/release lock order, but never stall the video worker
	// behind a press or release that may be changing the captured pixels.
	if !s.inputMu.TryLock() {
		return true
	}
	defer s.inputMu.Unlock()
	if !s.canInjectLocked() {
		return false
	}
	if !s.heldMu.TryLock() {
		return true
	}
	defer s.heldMu.Unlock()
	// Touch drags mapped to mouse buttons share heldBtn. Raw InTouch events
	// only raise the pulse; the session does not retain contact IDs.
	return len(s.heldKey) != 0 || len(s.heldBtn) != 0
}
