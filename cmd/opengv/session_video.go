package main

import (
	"opengv/internal/desktopcore"
	"opengv/internal/proto"
)

const sessionMaxFragments = desktopcore.MaxFragments

type sessionAccessUnit struct {
	id   uint16
	data []byte
}

// Keep the display transition's private unit type without copying the payload.
func asSessionUnit(u desktopcore.AccessUnit) sessionAccessUnit {
	return sessionAccessUnit{id: u.ID, data: u.Data}
}

func sessionHasIDR(au []byte) bool {
	return proto.HasAnnexBIDR(au)
}
