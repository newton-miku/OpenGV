package account

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"net/netip"
	"time"

	"golang.org/x/time/rate"
)

const guestIdentityPath = desktopPrefix + "guest-identity"

type guestIdentityResponse struct {
	DeviceID string `json:"deviceId"`
}

// bindGuestDeviceID is the common admission step for allocation and opening a
// receiver. The caller holds s.mu, checked peer policy before any allocation,
// and counted live receivers. Neither the binding nor its ID is a credential.
func (s *Server) bindGuestDeviceID(now time.Time, peer, idKey string, subjectPeer netip.Addr, requirePeer bool, activeReceivers int) (string, int) {
	g := s.guests
	for key, bucket := range g.peers {
		if now.Sub(bucket.seen) > 2*time.Minute {
			delete(g.peers, key)
		}
	}
	if activeReceivers >= maxGuestReceivers ||
		!allowLoginBucket(g.peers, peer, now, rate.Every(10*time.Second), 4) || !g.global.AllowN(now, 1) {
		return "", http.StatusTooManyRequests
	}
	id, err := s.guestDeviceBindings.getOrAllocateDeviceID(idKey, s.deviceIDRandom, s.accountOwnsDeviceIDLocked)
	if errors.Is(err, errDeviceIDCollision) {
		return "", http.StatusConflict
	}
	if err != nil {
		return "", http.StatusInternalServerError
	}
	if s.risk.denied(now, riskSubject{device: id, peer: subjectPeer}, requirePeer) {
		return "", http.StatusForbidden
	}
	return id, http.StatusOK
}

func (s *Server) handleGuestIdentity(w http.ResponseWriter, r *http.Request) {
	if len(r.Header.Values("Authorization")) != 0 || r.URL.RawQuery != "" || r.URL.EscapedPath() != guestIdentityPath || r.ContentLength < 0 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || media != "application/json" || len(r.Header.Values("Content-Type")) != 1 {
		w.WriteHeader(http.StatusUnsupportedMediaType)
		return
	}
	if r.ContentLength > maxRequest {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxRequest+1))
	if len(body) > maxRequest {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	}
	var public string
	if err != nil || !decodeRiskFields(body, map[string]any{"idKey": &public}) || !validViewPublicKey(public) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	id, status := s.reserveGuestIdentity(r, public)
	switch status {
	case http.StatusOK:
		writeJSON(w, guestIdentityResponse{DeviceID: id})
	case http.StatusForbidden:
		writeRiskBlocked(w)
	default:
		w.WriteHeader(status)
	}
}

func (s *Server) reserveGuestIdentity(r *http.Request, idKey string) (string, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lock == nil || s.guests == nil {
		return "", http.StatusNotFound
	}
	now, peer := s.now(), s.riskPeerIP(r)
	if s.risk.denied(now, riskSubject{peer: peer}, true) {
		return "", http.StatusForbidden
	}
	// Apply the same live-receiver capacity limit without reaping, replacing
	// or renewing any lease on behalf of a display-only caller.
	active := 0
	for _, lease := range s.guests.byToken {
		if lease.active(now) {
			active++
		}
	}
	return s.bindGuestDeviceID(now, loginPeer(r.RemoteAddr), idKey, peer, true, active)
}
