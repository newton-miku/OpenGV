package main

import "time"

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
