package host

import "time"

// The 10-second wall timer is a recovery backstop, independent of the
// encoder GOP. Replacing an already refined still with a one-frame-budget
// IDR can make it visibly worse and trigger another burst of P pictures.
// Only adjust this timer with a verified tail and negotiated recovery:
// LAN repair or PublicVideoV1. Explicit requests, decoder boundaries,
// the hardware GOP and the timing of user input are unaffected.
func (s *session) periodicKeyDue(now, lastIDR time.Time, d frameDamage, input bool) bool {
	age := now.Sub(lastIDR)
	due := age >= periodicKey
	// A pointer-only acquisition just before the deadline can precede
	// the first visible result just after it. Nothing else needs an
	// early decision, including a pointer whose window expires by then.
	if !due && (!d.pointerOnly || age <= periodicKey-inputHold) {
		return false
	}
	p := &s.pacing
	if !s.nvenc || !(s.repair != nil && s.allowVideoTail() || s.publicTailEnabled()) || s.videoTailV1 == 0 ||
		!p.enabled || !p.verified || p.pending || s.needsIDR {
		return due
	}
	// Do not extend the wake exception to WAN. Only repetitive, confirmed
	// stills qualify, never motion, an input pulse or a stream beyond 30s.
	if s.desktop != nil {
		return due && (age >= repaintKeyMax || input || !d.identical || !p.repeating(now))
	}
	// Further pointer moves cannot slide this window. choose clears it
	// on the first desktop presentation or an explicit key request.
	if p.pointerAt.After(lastIDR) && !now.Before(p.pointerAt) && now.Sub(p.pointerAt) < inputHold {
		return false
	}
	// A desktop that stopped drawing before the deadline may only send
	// ONE patch on wake. A low-latency IDR would discard all the refined
	// background with no following pictures to repair it. Send this update
	// immediately on the existing chain. Its offer consumes the exception:
	// it is now after the original deadline, which never moves. Timeouts do
	// not create frames, and continuous repaints still refresh by 30s.
	r := d.tiny
	patch := r[0] >= 0 && r[1] >= 0 && r[2] > r[0] && r[3] > r[1]
	if (input || now.Before(p.interactiveUntil) || patch) && p.lastOffer.After(lastIDR) &&
		p.lastOffer.Sub(lastIDR) < periodicKey && now.Sub(p.lastOffer) >= stillArm {
		// Qualify the pre-wake picture before choose replaces lastOffer.
		// The pointer itself cannot prove refinement after the last IDR.
		if d.pointerOnly {
			p.pointerAt = now
		}
		return false
	}
	return due && (age >= repaintKeyMax || input || !d.identical || !p.repeating(now))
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
