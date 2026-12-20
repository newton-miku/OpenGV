package account

import (
	"net/http"
	"net/url"
)

// The optional QR queue belongs to the mux. Resolve it locally, just as
// EnableQRLogin does; no HTTP handler runs under the directory lock.
func (s *Server) revokeDeviceQRLocked(en enrollment) {
	if s.mux == nil {
		return
	}
	h, _ := s.mux.Handler(&http.Request{Method: http.MethodPost, URL: &url.URL{Path: qrLoginPrefix + "start"}})
	q, ok := h.(*qrLoginQueue)
	if !ok {
		return
	}

	// Retire both roles before dropping the reviewer session. Checking just
	// targetLogin at redemption misses a nil -> login -> nil transition.
	// An uninspected ticket has no account, and two accounts may legitimately
	// use the same installation.
	for id, p := range q.requests {
		reviewer, bound := s.sessions[p.reviewer]
		if !bound || reviewer.device.username != en.username {
			continue
		}
		if reviewer.device == en || p.install == en.installation {
			delete(q.requests, id)
		}
	}
}
