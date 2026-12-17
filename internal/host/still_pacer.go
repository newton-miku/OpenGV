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
	changes, stride uint8  // contiguous real changes in the current and previous full interval
	fullStrides     uint8  // consecutive matching full intervals, modulo 2*3*5
	pending         bool
	sawRepaint      bool
}

const (
	stillArm  = 750 * time.Millisecond
	stillGap  = 100 * time.Millisecond
	stillTick = 200 * time.Millisecond
	stillPoll = 32 * time.Millisecond
)

func (p *stillPacer) clearStride() {
	p.changes, p.stride, p.fullStrides = 0, 0, 0
}

func (p *stillPacer) clearBurst() {
	p.area, p.since = [4]int32{}, time.Time{}
	p.clearStride()
	p.spacing, p.sawRepaint = [2]time.Duration{}, false
}

func (p *stillPacer) tagCapture() {
	p.latest++
	if p.latest == 0 {
		p.latest++ // zero means uncorrelated output
	}
	p.pending = true // even an immediately offered input may still be in flight
}

// A fixed stride visits every phase of cycles of length 2, 3, 4 and 5
// exactly when it shares none of their prime factors.
func aliasesShortCycle(n int) bool {
	return n%2 == 0 || n%3 == 0 || n%5 == 0
}

// Advance one acquisition at most, and only after a full dense interval.
// At 40 Hz always alternating 8 and 7 advances by 15, locking out phases
// of both 3- and 5-frame cycles. Wait for a block whose total is coprime
// to all short periods (8+8+7 = 23). Never hold an already due offer.
func (p *stillPacer) earlyOffer(age, gap time.Duration) bool {
	if p.stride < 6 || p.changes != p.stride-1 ||
		age < stillTick-min(gap+time.Nanosecond, 34*time.Millisecond) {
		return false
	}
	span := int(p.fullStrides)*int(p.stride) + int(p.changes)
	return aliasesShortCycle(int(p.stride)) && !aliasesShortCycle(span)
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
		p.clearStride()
	}
	if p.sawRepaint {
		p.clearStride()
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
	age := now.Sub(p.lastOffer)
	if now.Sub(p.since) < stillArm || p.lastOffer.IsZero() {
		p.clearStride()
	} else if age >= stillTick {
		if p.stride != p.changes {
			p.fullStrides = 0
		}
		p.stride, p.changes = p.changes, 0
		// Dropping 30 full intervals preserves divisibility by 2, 3 and 5.
		p.fullStrides = (p.fullStrides + 1) % (2 * 3 * 5)
	} else if p.earlyOffer(age, gap) {
		p.clearStride() // require a full interval before advancing again
	} else {
		return false
	}
	p.lastOffer = now
	return true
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
