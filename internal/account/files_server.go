package account

import (
	"net/http"
	"time"
)

func (s *Server) registerFileRoutes() {
	s.mux.HandleFunc("PUT "+filePrefix+"receiver", s.setFileReceiver)
	s.mux.HandleFunc("DELETE "+filePrefix+"receiver", s.setFileReceiver)
	s.registerPairRoutes(fileInvitations, scopeFiles)
}

// Only an enrolled login may advertise its own file inbox. Revoke drops
// only incoming file invitations; it does not change viewing or control.
func (s *Server) setFileReceiver(w http.ResponseWriter, r *http.Request) {
	if r.ContentLength != 0 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	s.withViewAuth(w, r, func(now time.Time, key tokenHash, a activeSession) viewResponse {
		if r.Method == http.MethodPut {
			a.filesUntil, a.seen = now.Add(viewReceiverTTL), now
		} else {
			a.filesUntil = time.Time{}
			s.dropReceiverInvites(key, scopeFiles)
		}
		s.sessions[key] = a
		return viewStatus(http.StatusNoContent)
	})
}
