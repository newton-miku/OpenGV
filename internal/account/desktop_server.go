package account

import (
	"net/http"
	"time"
)

func (s *Server) setDesktopReceiver(w http.ResponseWriter, r *http.Request) {
	var req desktopReceiverRequest
	if r.Method == http.MethodPut {
		if !readAccountJSON(w, r, &req, maxRequest) {
			return
		}
		if !req.Mode.receiving() || (req.IDKey != "" && !validViewPublicKey(req.IDKey)) || (r.URL.Path == desktopPrefix+"id-receiver" && req.IDKey == "") {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
	}
	s.withViewAuth(w, r, func(now time.Time, key tokenHash, a activeSession) viewResponse {
		// Only a continuous lease may keep pending invitations, including
		// sealed Web-ID responses that the browser hasn't collected yet.
		if req.Mode != a.desktopMode || req.IDKey != a.desktopIDKey || !now.Before(a.desktopUntil) {
			s.dropReceiverInvites(key, scopeDesktop)
		}
		a.desktopMode, a.desktopIDKey = req.Mode, req.IDKey
		a.desktopUntil = time.Time{}
		if req.Mode.receiving() {
			a.desktopUntil, a.seen = now.Add(viewReceiverTTL), now
		}
		s.sessions[key] = a
		return viewStatus(http.StatusNoContent)
	})
}

// The broker never accepts an invitation or grants desktop access for an app.
// Only the receiver token may record admission after both signals are present.
func (s *Server) admitDesktopInvite(w http.ResponseWriter, r *http.Request) {
	if r.ContentLength != 0 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	s.withPairAuth(w, r, true, func(now time.Time, key tokenHash, receiver activeSession) viewResponse {
		v := s.viewInvites[r.PathValue("id")]
		if v == nil || v.scope() != scopeDesktop || v.receiver != key {
			return viewStatus(http.StatusNotFound)
		}
		if v.admitted {
			return s.receiverGrantResponse(v, key, v.desktopInvitation())
		}
		if v.invitation.State != ViewAccepted || v.offer == "" || v.answer == "" {
			return viewStatus(http.StatusConflict)
		}
		for _, other := range s.viewInvites {
			if other.admitted && other.receiver == key {
				return viewStatus(http.StatusConflict)
			}
		}
		v.admitted = true
		s.daily.record(now, v.invitation.Viewer.ID)
		v.invitation.ExpiresAt = desktopAdmittedUntil(now, s.sessions[v.viewer], receiver)
		v.offer, v.answer = "", ""
		return s.receiverGrantResponse(v, key, v.desktopInvitation())
	})
}
