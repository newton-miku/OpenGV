package account

import (
	"errors"
	"net/http"
	"net/netip"
	"time"
)

const riskPolicyHeader = "X-OpenGV-Policy"

// ErrPolicyBlocked distinguishes broker moderation from expired credentials.
var ErrPolicyBlocked = errors.New("当前连接受服务端风控限制")

// TrustRiskLoopbackProxy opts in to a single address supplied by a trusted
// local reverse proxy. The proxy must overwrite X-Real-IP on every request.
func (s *Server) TrustRiskLoopbackProxy(enabled bool) {
	s.trustRiskLoopbackProxy.Store(enabled)
}

func (s *Server) riskPeerIP(r *http.Request) netip.Addr {
	return brokerPeerIP(r, s.trustRiskLoopbackProxy.Load())
}

func writeRiskBlocked(w http.ResponseWriter) {
	w.Header().Set(riskPolicyHeader, "blocked")
	w.WriteHeader(http.StatusForbidden)
}

// Only observed, recent heartbeats contribute an IP to a lookup made on
// behalf of another peer. The diagnostic inventory is deliberately ignored.
func recentRiskPeer(now, observed time.Time, peer netip.Addr) netip.Addr {
	if !observed.IsZero() && !now.Before(observed) && now.Sub(observed) < onlineFor {
		return peer
	}
	return netip.Addr{}
}

// Called with the directory lock. guest is represented only by its active
// lease and never treated as an account session.
func (s *Server) riskSubjectLocked(now time.Time, key tokenHash, a activeSession) riskSubject {
	if a.device.username != "" {
		d := s.data.Users[a.device.username].Devices[a.device.installation]
		return riskSubject{account: a.device.username, device: d.ID, peer: recentRiskPeer(now, a.riskSeen, a.riskPeer)}
	}
	if g := s.guestReceiver(key, now); g != nil {
		return riskSubject{device: g.id, peer: recentRiskPeer(now, g.riskSeen, g.riskPeer)}
	}
	return riskSubject{}
}

func (s *Server) riskDeniesTokenLocked(now time.Time, key tokenHash, a activeSession) bool {
	return len(s.risk.rules) != 0 && s.risk.denied(now, s.riskSubjectLocked(now, key, a), false)
}

func (s *Server) guardRequestLocked(r *http.Request, now time.Time, key tokenHash, a activeSession) bool {
	if len(s.risk.rules) == 0 {
		return false
	}
	sub := s.riskSubjectLocked(now, key, a)
	sub.peer = s.riskPeerIP(r)
	if !s.risk.denied(now, sub, true) {
		return false
	}
	s.suspendRiskAccessLocked(key, a)
	return true
}

// A block clears online/receiving state and current signaling, not the
// durable login. Lifting a block does not silently re-enable receiving.
func (s *Server) suspendRiskAccessLocked(key tokenHash, a activeSession) {
	if a.device.username == "" {
		if s.guests != nil {
			s.dropGuestReceiver(key)
		}
		return
	}
	a.seen = time.Time{}
	a.desktopMode, a.desktopUntil, a.desktopIDKey = DesktopOff, time.Time{}, ""
	a.viewUntil, a.filesUntil = time.Time{}, time.Time{}
	s.sessions[key] = a
	s.dropViewInvites(key)
}

// Apply just the newly committed rule once to existing state, keeping work
// bounded by live sessions rather than the number of configured rules.
func (s *Server) applyRiskPolicyLocked(now time.Time, row riskRule) {
	policy := riskRuleStore{rules: []riskRule{row}}
	for key, a := range s.sessions {
		if now.Before(a.expires) && policy.denied(now, s.riskSubjectLocked(now, key, a), false) {
			s.suspendRiskAccessLocked(key, a)
		}
	}
	if s.guests != nil {
		for key, g := range s.guests.byToken {
			if g.active(now) && policy.denied(now, s.riskSubjectLocked(now, key, g.signalingSession()), false) {
				s.dropGuestReceiver(key)
			}
		}
	}
}
