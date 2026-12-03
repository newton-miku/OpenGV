package account

import "time"

// The server lock serializes both durable directories. Guest binding locks are
// always taken after it; guest opt-in and receiver liveness do not free a number.
func (s *Server) enrollmentForDeviceIDLocked(id string) (enrollment, bool) {
	for name, user := range s.data.Users {
		for install, d := range user.Devices {
			if d.ID == id {
				return enrollment{name, install}, true
			}
		}
	}
	return enrollment{}, false
}

func (s *Server) accountOwnsDeviceIDLocked(id string) bool {
	_, exists := s.enrollmentForDeviceIDLocked(id)
	return exists
}

func (s *Server) newAccountDeviceIDLocked() (string, error) {
	return unusedDeviceID(s.deviceIDRandom, func(id string) bool {
		return s.accountOwnsDeviceIDLocked(id) || s.guestDeviceBindings.hasDeviceID(id)
	})
}

// deviceIDReceiverLocked resolves only a live, opted-in receiver for a public
// number. If two historical bindings claim it, neither desktop nor web may
// pick a winner, even if only one is online. Account-scoped access is separate.
func (s *Server) deviceIDReceiverLocked(id string, now time.Time) (tokenHash, string) {
	if en, found := s.enrollmentForDeviceIDLocked(id); found {
		if s.guestDeviceBindings.hasDeviceID(id) {
			return tokenHash{}, ""
		}
		if key, ok := s.byDevice[en]; ok {
			if peer, live := s.sessions[key]; live && now.Before(peer.expires) &&
				peer.desktopMode.receiving() && peer.desktopIDKey != "" && now.Before(peer.desktopUntil) {
				return key, peer.desktopIDKey
			}
		}
		return tokenHash{}, ""
	}
	if s.guests != nil {
		if key, ok := s.guests.byID[id]; ok {
			if g := s.guestReceiver(key, now); g != nil {
				return key, g.idKey
			}
		}
	}
	return tokenHash{}, ""
}
