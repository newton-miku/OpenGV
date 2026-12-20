package account

import (
	"encoding/hex"
	"maps"
	"time"
)

// storedLogin is the durable part of a device login. Receiving leases,
// presence and invitations are intentionally excluded.
type storedLogin struct {
	TokenHash string    `json:"tokenHash"`
	ExpiresAt time.Time `json:"expiresAt"`
}

func (l storedLogin) key() (key tokenHash, ok bool) {
	if len(l.TokenHash) != hex.EncodedLen(len(key)) {
		return key, false
	}
	_, err := hex.Decode(key[:], []byte(l.TokenHash))
	return key, err == nil
}

// restoreLogins is used only before the server starts accepting requests.
func (s *Server) restoreLogins(now time.Time) {
	for username, user := range s.data.Users {
		for install, device := range user.Devices {
			l := device.Login
			if l == nil || !now.Before(l.ExpiresAt) {
				continue
			}
			key, ok := l.key()
			if !ok {
				continue // readDirectory already validates every row
			}
			en := enrollment{username, install}
			s.byDevice[en] = key
			s.sessions[key] = activeSession{device: en, when: time.Unix(device.LastLogin, 0), expires: l.ExpiresAt}
		}
	}
}

// revokeDeviceLoginLocked removes the credential durably before reporting
// success. An I/O error leaves both views unchanged so the caller can retry.
func (s *Server) revokeDeviceLoginLocked(en enrollment) error {
	u := s.data.Users[en.username]
	d, known := u.Devices[en.installation]
	if known && d.Login != nil {
		u.Devices = maps.Clone(u.Devices)
		d.Login = nil
		u.Devices[en.installation] = d
		if err := s.save(s.data.withUser(en.username, u)); err != nil {
			return err
		}
	}
	s.revokeDeviceQRLocked(en)
	s.dropDeviceLoginLocked(en)
	return nil
}

func (s *Server) dropDeviceLoginLocked(en enrollment) {
	if old, has := s.byDevice[en]; has {
		delete(s.byDevice, en)
		s.dropLoginStateLocked(old)
	}
}

func (s *Server) dropLoginStateLocked(key tokenHash) {
	delete(s.sessions, key)
	delete(s.wallpapers, key)
	s.dropViewInvites(key)
}

// Both indexes must identify this login. In particular an old request must
// never be allowed to log out a replacement for the same enrollment.
func (s *Server) currentLoginLocked(key tokenHash, now time.Time) (activeSession, bool) {
	a, live := s.sessions[key]
	if !live {
		return activeSession{}, false
	}
	current, bound := s.byDevice[a.device]
	if !bound || current != key {
		s.dropLoginStateLocked(key)
		return activeSession{}, false
	}
	if _, exists := s.data.Users[a.device.username].Devices[a.device.installation]; !exists || !now.Before(a.expires) {
		s.dropDeviceLoginLocked(a.device)
		return activeSession{}, false
	}
	return a, true
}
