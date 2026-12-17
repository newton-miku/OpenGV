package host

import (
	"sync/atomic"
	"time"
)

// Peer requests and local send failures can arrive together. Only the former
// can restart an exhausted idle drain. Otherwise backpressure on the final
// replay would buy another full round of retries on a motionless desktop.
type keyframeRequests struct{ flags atomic.Uint32 }

const (
	peerKey uint32 = 1 << iota
	transportKey
)

func (r *keyframeRequests) Load() bool     { return r.flags.Load() != 0 }
func (r *keyframeRequests) fromPeer()      { r.flags.Or(peerKey) }
func (r *keyframeRequests) fromTransport() { r.flags.Or(transportKey) }

// Only the video worker owns the budget. Coalesce duplicate requests while
// a drain is still in progress, even if the previous IDR remains latched.
func (r *keyframeRequests) take(p *streamPacing) bool {
	flags := r.flags.Swap(0)
	if flags&peerKey != 0 && p.keyRetries >= maxTailRetries {
		p.keyRetries = 0
	}
	return flags != 0
}

// Preference resolution is local to the sender; only interactive sessions
// may coalesce frames. This does not extend any negotiated capability.
func stillPreviewEnabled(preferred, watchOnly bool) bool {
	return preferred && !watchOnly
}

type frameDamage struct {
	tiny        [4]int32
	identical   bool // full surface compared, never inferred from damage bounds
	pointerOnly bool // trusted DXGI pointer wake, no desktop presentation
}

type frameChoice uint8

const (
	skipFrame frameChoice = iota
	offerFrame
	replayFrame  // borrow LastFrame on the capture thread, only after a timeout
	recoverFrame // leave tracking and request a clean IDR using the original path
)

const (
	inputHold      = 250 * time.Millisecond
	repeatRefresh  = 500 * time.Millisecond
	maxTailRetries = 8
	periodicKey    = 10 * time.Second
	repaintKeyMax  = 3 * periodicKey
)

// Video-worker-owned. verified is earned by a locally written access unit
// with a real capture tag, not by opening an encoder or offering pixels.
type streamPacing struct {
	stillPacer
	sourceBase            uint64 // last tag before this source opened (zero is reserved)
	enabled, verified     bool
	allowTail             bool // the session may re-evaluate eligibility on a real backend change
	tailOnly              bool // hardware MFT can return the previous picture even without coalescing
	hardwareMFT           bool // actual transform, retained while retries are paused
	receiptPoll           bool // one short wait after a delayed exact repaint
	lostReceipt           bool // ask for a clean key once, never on every untagged batch
	interactiveUntil      time.Time
	receiptUntil          time.Time // idle deadline shared by the probe and its remainder
	pointerAt             time.Time // first pointer-only wake after quiet, never sliding
	repeatSince, repeatAt time.Time
	patchSince            time.Time // exact repaints of one tiny area, even across isolated changes
	retries               int       // timeout replays for the current capture tag
	keyRetries            int       // idle replays for a latched hardware MFT IDR request
}

func (p *streamPacing) start(preferred, watchOnly, webInvite bool) {
	p.hardwareMFT, p.lostReceipt, p.keyRetries = false, false, 0
	p.enabled = stillPreviewEnabled(preferred, watchOnly) && !webInvite
	// Resolve the actual encoder on the first offer, before any write. No
	// DXGI activity metadata or frame suppression when pacing is off.
	// A future switch to a hardware MFT must protect its delayed final
	// output even after pacing was disabled by a failed NVENC session.
	p.allowTail = !watchOnly && !webInvite
	p.tailOnly = p.allowTail && !p.enabled
}

func (p *streamPacing) tracking() bool { return p.enabled || p.tailOnly }

// An explicit IDR may need the cache even after the tail was confirmed.
// Don't keep polling fast on a cache miss or an unresponsive encoder.
func (p *streamPacing) captureWaitMS(needKey bool) int {
	wait := p.waitMS()
	if !p.tracking() || p.latest == 0 || p.retries >= maxTailRetries || p.keyRetries >= maxTailRetries {
		return wait
	}
	const poll = int(stillPoll / time.Millisecond)
	if p.enabled && p.hardwareMFT && !p.pending {
		// Only split a settled idle wait. A pending tag still owns its
		// normal flush/retry path, even if the repaint was offered.
		if p.receiptPoll {
			if p.receiptUntil.IsZero() {
				p.receiptUntil = time.Now().Add(time.Duration(wait) * time.Millisecond)
			}
			return poll
		}
		if !p.receiptUntil.IsZero() {
			// Called after cadence.reserve: charge at least the probe,
			// including any scheduling delay. Zero never blocks DXGI.
			remaining := int(time.Until(p.receiptUntil) / time.Millisecond)
			wait = max(0, min(wait-poll, remaining))
		}
	}
	if needKey {
		return min(wait, poll)
	}
	return wait
}

func (p *streamPacing) newSource() {
	p.sourceBase = p.latest
	p.resetSource() // never reuse tags across a display or encoder reopen
	p.verified, p.retries, p.interactiveUntil = false, 0, time.Time{}
	p.hardwareMFT, p.lostReceipt, p.receiptPoll = false, false, false
	p.keyRetries = 0
	p.receiptUntil = time.Time{}
	p.pointerAt = time.Time{}
	p.repeatSince, p.repeatAt, p.patchSince = time.Time{}, time.Time{}, time.Time{}
}

// An IDR can also come from the encoder's own frame-count GOP. Even when
// the input is unchanged, the new reference needs full-speed refinement.
// Do not reset attribution or discard an outstanding delayed picture.
func (p *streamPacing) keyWritten() {
	p.keyRetries = 0
	p.repeatSince, p.repeatAt, p.patchSince = time.Time{}, time.Time{}, time.Time{}
	p.pointerAt = time.Time{}
	p.clearBurst()
}

func (p *streamPacing) withinRepeatGap(now time.Time) bool {
	return !now.Before(p.repeatAt) && now.Sub(p.repeatAt) <= stillGap
}

func (p *streamPacing) repeating(now time.Time) bool {
	return p.enabled && p.verified && !p.pending && !now.Before(p.interactiveUntil) &&
		!p.repeatSince.IsZero() && now.Sub(p.repeatSince) >= stillArm && p.withinRepeatGap(now)
}

// A delayed MFT can return the previous offer. Track exact repaints
// through that delay but only suppress one after a matching receipt.
func (p *streamPacing) skipRepeat(now time.Time) bool {
	gap := !p.withinRepeatGap(now)
	if p.repeatSince.IsZero() || gap {
		p.repeatSince = now
	}
	if p.patchSince.IsZero() || gap {
		p.patchSince = now
	}
	p.repeatAt = now
	if p.pending {
		return false
	}
	// A blinking caret can change every 500 ms. Always pass each isolated
	// change, but don't spend the next 500 ms encoding every duplicate.
	// This weaker evidence must never qualify for a longer IDR interval.
	age := now.Sub(p.lastOffer)
	return now.Sub(p.repeatSince) >= stillArm && age < repeatRefresh ||
		!p.since.IsZero() && now.Sub(p.patchSince) >= stillArm && age < stillTick
}

// Re-evaluate the default policy only for a new backend. Reconfiguration
// on the same uncorrelated driver must not reset an exhausted retry budget.
func (p *streamPacing) backendChanged() {
	p.newSource()
	p.tailOnly = p.allowTail && !p.enabled
}

func (p *streamPacing) disable() {
	p.enabled, p.tailOnly = false, false
	p.newSource()
}

// All negotiated SDR codecs must still earn verified via a written picture.
func (p *streamPacing) useNVENC() {
	p.hardwareMFT = false
	if p.tailOnly {
		p.disable()
	}
}

// Only reached for the MF encoder actually about to produce the stream,
// after the dedicated NVENC path has had its chance. The standard software
// MFT can retain pictures longer than the tail budget, even after a receipt.
func (p *streamPacing) useLegacyMFT(hardware bool) bool {
	if !p.tracking() {
		if !hardware {
			p.hardwareMFT = false // abandon any paused hardware tail
		}
		return false
	}
	p.hardwareMFT = hardware
	if hardware {
		return false
	}
	p.disable()
	return true
}

// A matching P picture can settle the tail without satisfying a latched
// IDR request. Bound idle replays separately, even with intact receipts.
func (p *streamPacing) retryIdleKey() frameChoice {
	if p.keyRetries >= maxTailRetries {
		return skipFrame
	}
	p.keyRetries++
	return replayFrame
}

// Every fresh frame is classified; a periodic keyframe is a priority only
// when there are pixels to send. It must not manufacture ordinary idle frames.
func (p *streamPacing) choose(now time.Time, fresh, timeout bool, damage frameDamage, input, needKey, periodic bool) frameChoice {
	// Only the first empty acquisition carries the idle deadline forward.
	// Fresh pixels, an IDR request, or the second acquisition consume it.
	probeTimeout := !fresh && timeout && !needKey && p.receiptPoll && !p.receiptUntil.IsZero()
	p.receiptPoll = false
	if !probeTimeout {
		p.receiptUntil = time.Time{}
	}
	mftTail := p.hardwareMFT && p.allowTail
	if !needKey {
		p.keyRetries = 0
	}
	if mftTail && p.lostReceipt && fresh {
		// Offer known duplicates at full cadence without granting
		// an exhausted or pending picture another retry budget.
		if damage.identical {
			p.lastOffer = now
			return offerFrame
		}
		// The normal tail-only path has no activity metadata.
		// Every unclassified acquisition needs its own tag.
		p.tailOnly = true
	}
	if !p.tracking() {
		if fresh {
			return offerFrame
		}
		if timeout && needKey {
			if mftTail {
				return p.retryIdleKey()
			}
			return replayFrame
		}
		return skipFrame
	}
	if input {
		p.interactiveUntil = now.Add(inputHold)
	}
	hot := now.Before(p.interactiveUntil)
	priority := !p.enabled || !p.verified || hot || needKey || periodic
	if probeTimeout && !priority && p.withinRepeatGap(now) {
		// The probe is not a repaint or a quiet gap. Keep both timers
		// anchored to real captures; input and key requests still win.
		return skipFrame
	}
	if !fresh || !damage.identical || priority {
		p.repeatSince = time.Time{}
	}
	// A short pulse (flash and return within stillGap) keeps evidence
	// for duplicates only. A longer animation has its own arming and
	// tail rules, which must not start on an intervening repaint.
	animation := !damage.identical && now.Sub(p.recent) <= stillGap && now.Sub(p.since) > stillGap
	if !fresh || priority || damage.tiny != p.area || p.since.IsZero() || animation {
		p.patchSince = time.Time{}
	}
	// Only periodicKeyDue can qualify a pointer wake against the last
	// written IDR. A stream of moves must not extend that window.
	if needKey || periodic || fresh && !damage.pointerOnly {
		p.pointerAt = time.Time{}
	}
	if fresh {
		prev := p.latest
		var offer bool
		if !priority && damage.identical {
			// Dirty bounds alone must not train a second, tiny-motion timer.
			offer = p.repaint(now, damage.tiny, p.skipRepeat(now))
			// This extra offer can return a one-picture-late receipt.
			// Keep the original short acquisition for one more turn in
			// case a key request crosses the write. An idle timeout
			// neither repeats the frame nor enables continuous polling.
			p.receiptPoll = offer && p.hardwareMFT && p.latest == prev
		} else {
			offer = p.encode(now, damage.tiny, priority)
		}
		// Redrawing an outstanding picture doesn't renew its retry budget.
		if p.latest != prev {
			p.retries = 0
		}
		if offer {
			return offerFrame
		}
	} else if timeout && (needKey || p.flush(now, hot)) {
		if mftTail && !p.pending {
			return p.retryIdleKey()
		}
		if p.pending && p.retries >= maxTailRetries {
			// Fence old receipts at sourceBase and stop fast polling.
			// The untagged recovery IDR may emerge on the next capture.
			// It must neither settle that capture nor request a second IDR.
			p.disable()
			p.hardwareMFT, p.lostReceipt = mftTail, mftTail
			return recoverFrame
		}
		p.retries = min(p.retries+1, maxTailRetries)
		return replayFrame
	}
	return skipFrame
}

// An encoder-only restart can retain DXGI's last picture, but not its tag.
// Call only after LastFrame returned pixels; a new display has no such cache.
func (p *streamPacing) cached(now time.Time) {
	if !p.tracking() {
		return
	}
	p.pointerAt = time.Time{}
	if p.latest == p.sourceBase {
		p.encode(now, [4]int32{}, true)
	} else {
		// A real replay is an offer too, unlike a mere timeout or
		// LastFrame cache miss. Never treat it as a new capture.
		p.lastOffer = now
	}
}

// Call only for a nonempty AU after all its fragments were accepted locally.
// A backend that does not return usable attribution immediately loses the
// privilege to coalesce; do not guess from the last input or FIFO adjacency.
// False asks the caller to request an IDR. True alone does not retire a tail.
func (p *streamPacing) written(seq uint64) bool {
	if !p.tracking() {
		return true
	}
	// Unsigned distances also cover a sequence wrap. A late output from the old
	// display may never qualify the new backend, even before its first IDR.
	if seq == 0 || seq == p.sourceBase || seq-p.sourceBase > p.latest-p.sourceBase {
		if p.hardwareMFT && p.allowTail {
			// A hardware MFT can concatenate several older samples. A
			// later IDR may still be one input behind the latest change.
			// Keep the pending tag and its bounded retry budget, but
			// never coalesce again on this backend or credit this write.
			already := p.lostReceipt
			p.enabled, p.verified = false, false
			p.tailOnly, p.lostReceipt = true, true
			return already
		}
		p.disable()
		return false
	}
	p.verified = true
	p.sent(seq)
	return true
}
