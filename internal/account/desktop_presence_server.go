package account

import (
	"net/http"
	"time"
)

const desktopPresenceTTL = 45 * time.Second

// liveDesktopPresenceExchangeLocked applies the desktop broker's expiry and
// receiver policy checks without reaping invitations or renewing a lease.
// The caller holds s.mu (read or write).
func (s *Server) liveDesktopPresenceExchangeLocked(v *viewExchange, now time.Time) bool {
	if v == nil || v.scope() != scopeDesktop || !now.Before(v.invitation.ExpiresAt) {
		return false
	}
	if viewer, ok := s.sessions[v.viewer]; !ok || !now.Before(viewer.expires) {
		return false
	}
	if receiver, ok := s.sessions[v.receiver]; ok {
		return now.Before(receiver.expires) && v.receiverEnabled(receiver, now)
	}
	if v.access == DesktopDirectory {
		return false
	}
	guest := s.guestReceiver(v.receiver, now)
	return guest != nil && v.receiverEnabled(guest.signalingSession(), now)
}

// activeDesktopPresenceLocked is a read-only snapshot predicate for rows in
// viewInvites. The timestamp is a best-effort controller report, not a grant.
func (s *Server) activeDesktopPresenceLocked(v *viewExchange, now time.Time) bool {
	return v != nil && v.admitted && v.invitation.State == ViewAccepted &&
		now.Before(v.desktopPresenceUntil) && s.liveDesktopPresenceExchangeLocked(v, now)
}

func (s *Server) handleDesktopPresence(w http.ResponseWriter, r *http.Request) {
	if r.ContentLength != 0 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	key, ok := bearer(r)
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	status := s.markDesktopPresence(r, key, r.PathValue("id"))
	if status == http.StatusForbidden {
		writeRiskBlocked(w)
		return
	}
	w.WriteHeader(status)
}

func (s *Server) markDesktopPresence(r *http.Request, key tokenHash, id string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	login, ok := s.sessions[key]
	if !ok || !now.Before(login.expires) {
		return http.StatusUnauthorized
	}
	if s.guardRequestLocked(r, now, key, login) {
		return http.StatusForbidden
	}
	v := s.viewInvites[id]
	if v == nil || v.viewer != key || !s.liveDesktopPresenceExchangeLocked(v, now) {
		return http.StatusNotFound
	}
	if !v.admitted || v.invitation.State != ViewAccepted {
		return http.StatusConflict
	}
	v.desktopPresenceUntil = now.Add(desktopPresenceTTL)
	return http.StatusNoContent
}
