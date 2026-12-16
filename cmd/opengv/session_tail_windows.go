package main

import (
	"time"

	"opengv/internal/media"
)

// Receipt of the final AU does not prove the decoder produced its pixels.
// This state belongs to the worker, not the UDP reorder/repair machinery.
type liveDecodeTail struct {
	since     time.Time
	unmatched uint64
	restored  bool
}

func (t *liveDecodeTail) pending() bool { return t.restored || !t.since.IsZero() }

// Called after draining a non-key submission. A held GPU picture never
// enters here. On an admitted LAN or an attempted pair, an ordinary P
// with no output can leave the last picture hidden even when subsequent
// calls return one each. A second output catches up one such picture.
// A restored predecessor is ambiguous until the next keyframe.
func (t *liveDecodeTail) drain(result media.ReadbackResult, outputs uint64, trackLag bool, codec byte, au []byte) {
	if result == media.ReadbackTail {
		t.restored = true
	}
	uncertain := t.restored || result == media.ReadbackBoth || result == media.ReadbackAborted
	if outputs != 0 {
		t.since = time.Time{}
		if !uncertain && t.unmatched == 0 {
			return // ordinary picture: no need to scan the AU
		}
	}
	picture := codec != 0 || sessionHasNonIDRSlice(au)
	if outputs == 0 {
		if !picture {
			return // metadata cannot postpone an existing quiet deadline
		}
		if trackLag && result == media.ReadbackPlain {
			t.unmatched++
		}
	} else {
		// An AVC delimiter or parameter set does not consume an output:
		// even a single picture can now settle a previous submission.
		extra := outputs
		if picture {
			extra--
		}
		t.unmatched -= min(t.unmatched, extra)
	}
	if t.unmatched > 0 || codec == 0 && picture && (outputs == 0 || uncertain) {
		// Restart the quiet interval, not the idle retry budget.
		t.since = time.Now()
	}
}

// A successful local write is not proof of delivery. The optional LAN
// control report names an existing 16-bit access unit, not a new stream.
type liveHostTail struct {
	at time.Time
	id uint16
}

type liveTailProbe struct {
	since         time.Time
	local, remote uint16
}

// A report may overtake its datagrams. Only consider a small forward gap
// that survives a full recovery interval with no local output or backlog.
// Do not advance the decode order or spend a separate retry budget.
func (p *liveTailProbe) missing(now time.Time, host *liveHostTail, last uint16, idle bool) bool {
	if idle && host != nil && !now.Before(host.at) && now.Sub(host.at) < 3*time.Second {
		if ahead := host.id - last; ahead > 0 && ahead <= 8 {
			if p.since.IsZero() || p.local != last || p.remote != host.id {
				*p = liveTailProbe{since: now, local: last, remote: host.id}
			}
			return now.Sub(p.since) >= liveDisplayIDRInterval
		}
	}
	*p = liveTailProbe{}
	return false
}
