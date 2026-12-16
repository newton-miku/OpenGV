package host

import "time"

// stillPacer is confined to the video worker. It holds timing and one rectangle,
// never pixels; a pending frame always means the newest complete capture.
type stillPacer struct {
	area            [4]int32
	since, recent   time.Time        // first and last actual changes while a tiny burst is active
	spacing         [2]time.Duration // recent change intervals containing exact repaints
	lastOffer       time.Time
	latest          uint64 // capture sequence, not an encoder call or network packet count
	changes, stride uint8  // contiguous real changes since and before the last offer
	pending         bool
	sawRepaint      bool
}

const (
	stillArm  = 750 * time.Millisecond
	stillGap  = 100 * time.Millisecond
	stillTick = 200 * time.Millisecond
	stillPoll = 32 * time.Millisecond
)

func (p *stillPacer) clearBurst() {
	p.area, p.since = [4]int32{}, time.Time{}
	p.changes, p.stride = 0, 0
	p.spacing, p.sawRepaint = [2]time.Duration{}, false
}

func (p *stillPacer) tagCapture() {
	p.latest++
	if p.latest == 0 {
		p.latest++ // zero means uncorrelated output
	}
	p.pending = true // even an immediately offered input may still be in flight
}

// encode only coalesces after a sustained burst in the exact same small rect.
// A gap, a new region, unclassified damage or a priority event passes immediately.
func (p *stillPacer) encode(now time.Time, area [4]int32, priority bool) bool {
	p.tagCapture()
	if priority || area[2] <= area[0] || area[3] <= area[1] {
		p.clearBurst()
		p.recent, p.lastOffer = now, now
		return true
	}
	gap := now.Sub(p.recent)
	if p.area != area || p.recent.IsZero() || gap < 0 || gap > stillGap {
		p.area, p.since, p.sawRepaint = area, now, false
		p.changes, p.stride = 0, 0
	}
	if p.sawRepaint {
		p.changes, p.stride = 0, 0
		// A single interval underestimates a 2:3 cadence. Age a longer
		// interval out after two changes, or immediately on dense motion.
		p.spacing[0], p.spacing[1] = gap, p.spacing[0]
	} else {
		p.spacing = [2]time.Duration{}
	}
	p.recent, p.sawRepaint = now, false
	if p.changes < 255 {
		p.changes++
	}
	// A 200 ms sample at 60 Hz can otherwise show only odd source
	// frames, making a two-state indicator look frozen. Following an
	// even, dense stride, take the previous phase one acquisition early
	// if the next change is due at the deadline. Never postpone a
	// sample, and don't extrapolate across intervening repaints.
	age := now.Sub(p.lastOffer)
	early := p.stride >= 6 && p.stride%2 == 0 && p.changes == p.stride-1 &&
		age >= stillTick-min(gap+time.Nanosecond, 34*time.Millisecond)
	if now.Sub(p.since) < stillArm || p.lastOffer.IsZero() || age >= stillTick || early {
		p.stride, p.changes = p.changes, 0
		p.lastOffer = now
		return true
	}
	return false
}

// repaint never starts or extends a run of changed pixels. Between changes
// of a running animation, allow one observed interleaved period (at most
// stillGap) rather than interpreting every other tick as a stopped animation.
func (p *stillPacer) repaint(now time.Time, area [4]int32, skip bool) bool {
	age := now.Sub(p.recent)
	if p.since.IsZero() || area != p.area || age < 0 {
		// Even outside a burst, these are the same pixels. A new tag
		// here would permanently outrun a one-picture-delayed encoder.
		p.clearBurst()
	} else {
		p.sawRepaint = true
	}
	// Anchor both deadlines to real events. Skips neither move the final
	// change forward nor postpone a regular offer. Keep feeding a delayed
	// encoder if the latest picture was already offered but not confirmed.
	grace := max(stillPoll, p.spacing[0], p.spacing[1])
	if skip || !p.since.IsZero() && p.recent.Sub(p.since) >= stillArm &&
		(!p.pending || p.recent.After(p.lastOffer)) && age < grace && now.Sub(p.lastOffer) < stillTick {
		return false
	}
	// Even past stillGap, a delayed output can confirm these exact pixels.
	// Only a real change starts a new burst in encode, not its repaint.
	if !p.pending {
		p.tagCapture()
	}
	p.lastOffer = now
	return true
}

// sent takes the capture sequence attributed to the encoded output, not the
// most recent submission. This is not an acknowledgement of network delivery.
func (p *stillPacer) sent(seq uint64) {
	if seq != 0 && seq == p.latest {
		p.pending = false
	}
}

// On a display/encoder change discard the old tail and its timing state.
// The first capture from the replacement source gets a different sequence.
func (p *stillPacer) resetSource() {
	*p = stillPacer{latest: p.latest}
}

// Clear the tail only after output. Limit the DXGI wait while a tail is owed;
// never sleep for the low frame rate: the first non-tiny update wakes DXGI.
func (p *stillPacer) waitMS() int {
	if p.pending {
		return int(stillPoll / time.Millisecond)
	}
	return 200
}

func (p *stillPacer) flush(now time.Time, wake bool) bool {
	// A submitted repaint can be newer than the actual change. A skipped
	// repaint doesn't move either timestamp or delay a timeout replay.
	sinceOffer := now.Sub(p.lastOffer)
	return p.pending && (wake || sinceOffer >= stillTick ||
		sinceOffer >= stillPoll && now.Sub(p.recent) >= stillPoll)
}
