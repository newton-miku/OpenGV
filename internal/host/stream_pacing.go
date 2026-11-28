package host

import "time"

// Preference resolution is local to the sender; only interactive sessions
// may coalesce frames. This does not extend any negotiated capability.
func stillPreviewEnabled(preferred, watchOnly bool) bool {
	return preferred && !watchOnly
}

type frameChoice uint8

const (
	skipFrame frameChoice = iota
	offerFrame
	replayFrame  // borrow LastFrame on the capture thread, only after a timeout
	recoverFrame // leave preview and request a clean IDR using the original path
)

const (
	inputHold      = 250 * time.Millisecond
	maxTailRetries = 8
)

// Video-worker-owned. verified is earned by a locally written access unit
// with a real capture tag, not by opening an encoder or offering pixels.
type streamPacing struct {
	stillPacer
	sourceBase        uint64 // last tag before this source opened (zero is reserved)
	enabled, verified bool
	interactiveUntil  time.Time
	retries           int
}

func (p *streamPacing) newSource() {
	p.sourceBase = p.latest
	p.resetSource() // never reuse tags across a display or encoder reopen
	p.verified, p.retries, p.interactiveUntil = false, 0, time.Time{}
}

func (p *streamPacing) disable() {
	p.enabled = false
	p.newSource()
}

// Only reached for the MF encoder actually about to produce the stream,
// after the dedicated NVENC path has had its chance. The standard software
// MFT can retain pictures longer than the tail budget, even after a receipt.
func (p *streamPacing) useLegacyMFT(hardware bool) bool {
	if !p.enabled || hardware {
		return false
	}
	p.disable()
	return true
}

// Every fresh frame is classified; a periodic keyframe is a priority only
// when there are pixels to send. It must not manufacture ordinary idle frames.
func (p *streamPacing) choose(now time.Time, fresh, timeout bool, area [4]int32, input, needKey, periodic bool) frameChoice {
	if !p.enabled {
		if fresh {
			return offerFrame
		}
		if timeout && needKey {
			return replayFrame
		}
		return skipFrame
	}
	if input {
		p.interactiveUntil = now.Add(inputHold)
	}
	hot := now.Before(p.interactiveUntil)
	if fresh {
		p.retries = 0
		if p.encode(now, area, !p.verified || hot || needKey || periodic) {
			return offerFrame
		}
	} else if timeout && (needKey || p.flush(now, hot)) {
		if p.pending {
			if p.retries >= maxTailRetries {
				p.disable()
				return recoverFrame
			}
			p.retries++
		}
		return replayFrame
	}
	return skipFrame
}

// Call only for a nonempty AU after all its fragments were accepted locally.
// A backend that does not return usable attribution immediately loses the
// privilege to coalesce; do not guess from the last input or FIFO adjacency.
func (p *streamPacing) written(seq uint64) bool {
	if !p.enabled {
		return true
	}
	// Unsigned distances also cover a sequence wrap. A late output from the old
	// display may never qualify the new backend, even before its first IDR.
	if seq == 0 || seq == p.sourceBase || seq-p.sourceBase > p.latest-p.sourceBase {
		p.disable()
		return false
	}
	p.verified = true
	p.sent(seq)
	return true
}
