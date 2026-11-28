package host

import "time"

// stillPacer is confined to the video worker. It holds timing and one rectangle,
// never pixels; a pending frame always means the newest complete capture.
type stillPacer struct {
	area          [4]int32
	since, recent time.Time
	lastOffer     time.Time
	latest        uint64 // capture sequence, not an encoder call or network packet count
	pending       bool
}

const (
	stillArm  = 750 * time.Millisecond
	stillGap  = 100 * time.Millisecond
	stillTick = 200 * time.Millisecond
	stillPoll = 32 * time.Millisecond
)

// encode only coalesces after a sustained burst in the exact same small rect.
// A gap, a new region, unclassified damage or a priority event passes immediately.
func (p *stillPacer) encode(now time.Time, area [4]int32, priority bool) bool {
	p.latest++
	if p.latest == 0 {
		p.latest++ // zero means uncorrelated output
	}
	p.pending = true // even an immediately offered input may still be in flight
	if priority || area[2] <= area[0] || area[3] <= area[1] {
		p.area, p.since, p.recent, p.lastOffer = [4]int32{}, time.Time{}, now, now
		return true
	}
	if p.area != area || p.recent.IsZero() || now.Sub(p.recent) > stillGap {
		p.area, p.since = area, now
	}
	p.recent = now
	if now.Sub(p.since) < stillArm || p.lastOffer.IsZero() || now.Sub(p.lastOffer) >= stillTick {
		p.lastOffer = now
		return true
	}
	return false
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
	return p.pending && (wake || now.Sub(p.recent) >= stillPoll || now.Sub(p.lastOffer) >= stillTick)
}
