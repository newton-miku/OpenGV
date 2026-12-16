package main

import (
	"time"

	"opengv/internal/desktopcore"
	"opengv/internal/proto"
)

const sessionMaxFragments = desktopcore.MaxFragments

type sessionAccessUnit struct {
	id        uint16
	reordered bool // independent of clock resolution and counter failures
	data      []byte
	queuedAt  time.Time
	held      time.Duration
}

// Keep the display transition's private unit type without copying the payload.
func (l *liveLink) asSessionUnit(u desktopcore.AccessUnit) sessionAccessUnit {
	a := sessionAccessUnit{id: u.ID, data: u.Data, reordered: !u.HeldAt.IsZero()}
	if !a.reordered {
		a.queuedAt = l.frameClock.Now()
		return a
	}
	// Use either two valid frame-clock endpoints or two Go readings.
	// Never pair a one-off QPC failure with the other counter reading.
	now := time.Now()
	a.queuedAt = l.frameClock.Stamp(now)
	if !a.queuedAt.IsZero() && !l.holdStart.IsZero() {
		a.held = max(0, a.queuedAt.Sub(l.holdStart))
	} else {
		a.held = max(0, now.Sub(u.HeldAt))
		if a.queuedAt.IsZero() {
			a.queuedAt = now
		}
	}
	return a
}

func sessionHasIDR(au []byte) bool {
	return proto.HasAnnexBIDR(au)
}
