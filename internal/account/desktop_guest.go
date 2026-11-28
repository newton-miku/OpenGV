package account

import (
	"context"
	"crypto/sha256"
	"net/http"
	"net/netip"
	"os"
	"time"

	"golang.org/x/time/rate"
)

const (
	guestReceiverPath = desktopPrefix + "guest-receiver"
	guestLifetime     = 8 * time.Hour
	maxGuestReceivers = 256
)

// GuestDesktopReceiver is a temporary, receive-only identity. Its ID is an
// address, not a credential. The token must stay on the receiving installation.
type GuestDesktopReceiver struct {
	DeviceID  string    `json:"deviceId"`
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expiresAt"`
}

type guestReceiverRequest struct {
	IDKey string `json:"idKey"`
}

type guestReceiverLease struct {
	id, idKey           string
	expires, leaseUntil time.Time
	riskPeer            netip.Addr
	riskSeen            time.Time
	incoming            *rate.Limiter
	profileChallenge    guestProfileChallenge // optional diagnostic proof, scoped to this lease
}

func (g *guestReceiverLease) active(now time.Time) bool {
	return g != nil && now.Before(g.expires) && now.Before(g.leaseUntil)
}

// Used only by receiver-side desktop signaling. A guest is never inserted
// into the authenticated account session map or the device directory.
func (g *guestReceiverLease) signalingSession() activeSession {
	return activeSession{expires: g.expires, desktopMode: DesktopAsk, desktopUntil: g.leaseUntil, desktopIDKey: g.idKey}
}

type guestReceiverRegistry struct {
	byToken map[tokenHash]*guestReceiverLease
	byID    map[string]tokenHash
	peers   map[string]loginBucket
	global  *rate.Limiter
}

// EnableGuestDesktop enables ephemeral receiving leases on this broker. It is
// opt-in, independent of the account directory, and does not enable guest TURN.
func (s *Server) EnableGuestDesktop() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lock == nil {
		return os.ErrClosed
	}
	if s.guests == nil {
		s.guests = &guestReceiverRegistry{
			byToken: make(map[tokenHash]*guestReceiverLease), byID: make(map[string]tokenHash),
			peers: make(map[string]loginBucket), global: rate.NewLimiter(rate.Every(time.Second), 12),
		}
	}
	return nil
}

// These helpers are called with s.mu held.
func (s *Server) guestReceiver(key tokenHash, now time.Time) *guestReceiverLease {
	if s.lock != nil && s.guests != nil {
		if g := s.guests.byToken[key]; g.active(now) {
			return g
		}
	}
	return nil
}

func (s *Server) dropGuestReceiver(key tokenHash) {
	if g := s.guests.byToken[key]; g != nil {
		delete(s.guests.byToken, key)
		// A newer lease for the same installation may already own this ID.
		if s.guests.byID[g.id] == key {
			delete(s.guests.byID, g.id)
		}
		s.dropReceiverInvites(key, scopeDesktop)
	}
}

func (s *Server) registerGuestReceiver(now time.Time, peer, idKey string, subjectPeer netip.Addr, requirePeer bool) viewResponse {
	if s.risk.denied(now, riskSubject{peer: subjectPeer}, requirePeer) {
		return viewStatus(http.StatusForbidden)
	}
	g := s.guests
	for key, row := range g.byToken {
		if !row.active(now) {
			s.dropGuestReceiver(key)
		}
	}
	for key, bucket := range g.peers {
		if now.Sub(bucket.seen) > 2*time.Minute {
			delete(g.peers, key)
		}
	}
	if len(g.byToken) >= maxGuestReceivers ||
		!allowLoginBucket(g.peers, peer, now, rate.Every(10*time.Second), 4) || !g.global.AllowN(now, 1) {
		return viewStatus(http.StatusTooManyRequests)
	}
	id, err := s.guestDeviceBindings.GetOrAllocateDeviceID(idKey)
	if err != nil {
		return viewStatus(http.StatusInternalServerError)
	}
	if s.risk.denied(now, riskSubject{device: id, peer: subjectPeer}, requirePeer) {
		return viewStatus(http.StatusForbidden)
	}
	var token string
	var key tokenHash
	for {
		token = NewSecret()
		key = sha256.Sum256([]byte(token))
		if _, accountUsed := s.sessions[key]; !accountUsed && g.byToken[key] == nil {
			break
		}
	}
	expires := now.Add(guestLifetime)
	g.byToken[key] = &guestReceiverLease{id: id, idKey: idKey, expires: expires,
		leaseUntil: now.Add(viewReceiverTTL), incoming: rate.NewLimiter(rate.Every(10*time.Second), 6)}
	g.byID[id] = key
	return viewJSON(&GuestDesktopReceiver{DeviceID: id, Token: token, ExpiresAt: expires})
}

func (s *Server) handleGuestReceiver(w http.ResponseWriter, r *http.Request) {
	var req guestReceiverRequest
	if r.Method == http.MethodPost {
		if len(r.Header.Values("Authorization")) != 0 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if !readAccountJSON(w, r, &req, maxRequest) {
			return
		}
		if !validViewPublicKey(req.IDKey) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
	} else if r.ContentLength != 0 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	resp := s.updateGuestReceiver(r, req)
	if resp.status == http.StatusForbidden {
		writeRiskBlocked(w)
	} else if resp.status == http.StatusOK {
		writeJSON(w, resp.body)
	} else {
		w.WriteHeader(resp.status)
	}
}

func (s *Server) updateGuestReceiver(r *http.Request, req guestReceiverRequest) viewResponse {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lock == nil || s.guests == nil {
		return viewStatus(http.StatusNotFound)
	}
	now := s.now()
	if r.Method == http.MethodPost {
		return s.registerGuestReceiver(now, loginPeer(r.RemoteAddr), req.IDKey, s.riskPeerIP(r), true)
	}
	key, ok := bearer(r)
	if !ok {
		return viewStatus(http.StatusUnauthorized)
	}
	g := s.guestReceiver(key, now)
	if g == nil {
		s.dropGuestReceiver(key)
		return viewStatus(http.StatusUnauthorized)
	}
	if r.Method == http.MethodDelete {
		s.dropGuestReceiver(key)
	} else {
		if s.guardRequestLocked(r, now, key, g.signalingSession()) {
			return viewStatus(http.StatusForbidden)
		}
		g.leaseUntil = now.Add(viewReceiverTTL)
		if r.Method == http.MethodPut && s.guests.byID[g.id] == key {
			g.riskPeer, g.riskSeen = s.riskPeerIP(r), now
			// Diagnostics are best effort: keep the lease and retry on the next renew.
			_ = s.guestDeviceBindings.recordProfilePeer(g.idKey, s.profilePeerIP(r))
		}
	}
	return viewStatus(http.StatusNoContent)
}

// OpenGuestDesktopReceiver allocates an address for an explicitly enabled local
// receiver. The returned token must be passed to the remote endpoint. Tokens
// expire after their guest lease expires, unaffected by repeated refresh calls.
func (s *Server) OpenGuestDesktopReceiver(ctx context.Context, idKey string) (*GuestDesktopReceiver, error) {
	if !validViewPublicKey(idKey) {
		return nil, ErrDesktopUnavailable
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lock == nil || s.guests == nil {
		return nil, ErrDesktopUnavailable
	}
	resp := s.registerGuestReceiver(s.now(), "", idKey, netip.Addr{}, false)
	if resp.status != http.StatusOK {
		return nil, ErrDesktopUnavailable
	}
	return resp.body.(*GuestDesktopReceiver), nil
}
