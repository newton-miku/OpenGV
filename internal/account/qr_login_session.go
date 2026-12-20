package account

import (
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"net/http"
	"net/netip"
	"time"
)

// issueDeviceLoginLocked is the post-authentication part of handleLogin.
// The caller holds s.mu, has authenticated en.username (not a request field),
// and supplies a normalized name and a bindingKey, never an installation secret.
// A delegated login cannot extend the authorizing session's absolute lifetime.
// Password login passes a zero notAfter.
func (s *Server) issueDeviceLoginLocked(now time.Time, peer netip.Addr, en enrollment, name string, notAfter time.Time) (LoginResult, int) {
	u, known := s.data.Users[en.username]
	if !known || (!notAfter.IsZero() && !now.Before(notAfter)) {
		return LoginResult{}, http.StatusGone
	}
	device, enrolled := u.Devices[en.installation]
	sub := riskSubject{account: en.username, device: device.ID, peer: peer}
	if s.risk.denied(now, sub, true) {
		return LoginResult{}, http.StatusForbidden
	}

	u.Devices = maps.Clone(u.Devices)
	if u.Devices == nil {
		u.Devices = make(map[string]storedDevice)
	}
	var victim enrollment
	if !enrolled {
		if len(u.Devices) >= MaxDevices {
			var found bool
			victim, found = s.selectEviction(u.Devices, en.username, now)
			if !found {
				return LoginResult{}, http.StatusConflict
			}
			delete(u.Devices, victim.installation)
		}
		id, err := s.newAccountDeviceIDLocked()
		if err != nil {
			return LoginResult{}, http.StatusInternalServerError
		}
		sub.device = id
		if s.risk.denied(now, sub, true) {
			return LoginResult{}, http.StatusForbidden
		}
		device.ID = id
	}
	token := NewSecret()
	key := sha256.Sum256([]byte(token))
	expires := now.UTC().Add(tokenLifetime)
	if !notAfter.IsZero() && notAfter.Before(expires) {
		expires = notAfter.UTC()
	}
	device.Name, device.LastLogin = name, now.Unix()
	device.Login = &storedLogin{TokenHash: hex.EncodeToString(key[:]), ExpiresAt: expires}
	u.Devices[en.installation] = device
	if err := s.save(s.data.withUser(en.username, u)); err != nil {
		return LoginResult{}, http.StatusInternalServerError
	}
	// Nothing observable changes on a failed write. A replacement inherits
	// the stable enrollment, not its leases, invitations, or wallpaper.
	if victim.installation != "" {
		s.dropDeviceLoginLocked(victim)
	}
	s.dropDeviceLoginLocked(en)
	s.byDevice[en] = key
	s.sessions[key] = activeSession{device: en, when: now, seen: now, expires: expires}
	return LoginResult{Token: token, ExpiresAt: expires, Snapshot: s.snapshot(en.username, device.ID, now)}, http.StatusOK
}
