package main

import (
	"time"

	"opengv/internal/desktopcore"
	"opengv/internal/proto"
)

const sessionMaxFragments = desktopcore.MaxFragments

type sessionAccessUnit struct {
	id       uint16
	data     []byte
	queuedAt time.Time
	held     time.Duration
}

// Keep the display transition's private unit type without copying the payload.
func (l *liveLink) asSessionUnit(u desktopcore.AccessUnit) sessionAccessUnit {
	a := sessionAccessUnit{id: u.ID, data: u.Data, queuedAt: l.frameClock.Now()}
	if !u.HeldAt.IsZero() {
		// Receiver uses the Go clock to arm the repair deadline.
		a.held = time.Since(u.HeldAt)
	}
	return a
}

func sessionHasIDR(au []byte) bool {
	return proto.HasAnnexBIDR(au)
}
