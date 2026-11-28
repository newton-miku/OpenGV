package account

import (
	"context"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"time"
)

const guestProfileKeyPath = deviceProfilePath + "/guest-challenge"
const guestProfileProofTTL = 90 * time.Second

type guestProfileChallenge struct {
	nonce   string
	expires time.Time
}
type guestProfileKeyResponse struct {
	ServerKey string `json:"serverKey"`
	Challenge string `json:"challenge"`
}

// An existing guest-receiver registration identifies a public X25519 key.
// Unlike an account enrollment, that identifier alone is not proof of its
// private key. Only a live receiver proving possession may replace durable
// hardware data. This independent use has a domain-separated key; no desktop
// invitation, password, ID number or access state participates in the proof.
func guestProfileMAC(local *ViewKey, peerKey, nonce string, lease tokenHash, p DeviceProfile) (string, bool) {
	if local == nil || local.private == nil || !ValidSecret(nonce) {
		return "", false
	}
	peer, err := parseViewPublicKey(peerKey)
	if err != nil {
		return "", false
	}
	shared, err := local.private.ECDH(peer)
	if err != nil {
		return "", false
	}
	defer clear(shared)
	key, err := hkdf.Key(sha256.New, shared, []byte(nonce), "OpenGV guest device inventory / 1", 32)
	if err != nil {
		return "", false
	}
	defer clear(key)
	mac := hmac.New(sha256.New, key)
	mac.Write(lease[:]) // fixed-width session binding before canonical profile JSON
	if err := json.NewEncoder(mac).Encode(p); err != nil {
		return "", false
	}
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), true
}

// Challenge issuance neither extends the lease nor marks a device online.
func (s *Server) handleGuestProfileKey(w http.ResponseWriter, r *http.Request) {
	k, ok := bearer(r)
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	s.mu.Lock()
	now := s.now()
	_, g, ok := s.profileSubjectLocked(k, now)
	if !ok || g == nil {
		s.mu.Unlock()
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if r.URL.RawQuery != "" || len(r.Header.Values("Origin")) != 0 || r.ContentLength != 0 {
		s.mu.Unlock()
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if s.guestProfileServerKey == nil {
		key, err := NewViewKey()
		if err != nil {
			s.mu.Unlock()
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		s.guestProfileServerKey = key
	}
	if g.profileChallenge.nonce == "" || !now.Before(g.profileChallenge.expires) {
		g.profileChallenge = guestProfileChallenge{nonce: NewSecret(), expires: now.Add(guestProfileProofTTL)}
	}
	out := guestProfileKeyResponse{ServerKey: s.guestProfileServerKey.Public(), Challenge: g.profileChallenge.nonce}
	s.mu.Unlock()
	writeJSON(w, out)
}

func (s *Server) verifyGuestProfileLocked(g *guestReceiverLease, k tokenHash, report profileReport, now time.Time) bool {
	c := g.profileChallenge
	if c.nonce == "" || !now.Before(c.expires) || !ValidSecret(report.GuestProof) {
		return false
	}
	want, ok := guestProfileMAC(s.guestProfileServerKey, g.idKey, c.nonce, k, report.DeviceProfile)
	if !ok || !hmac.Equal([]byte(want), []byte(report.GuestProof)) {
		return false
	}
	g.profileChallenge = guestProfileChallenge{} // single-use even when the disk write fails
	return true
}

// ReportGuestDeviceProfile is invoked only on explicit sharing. An inactive
// lease or the wrong receiver key never grants read or write access to data.
func (c *Client) ReportGuestDeviceProfile(ctx context.Context, token string, key *ViewKey, profile DeviceProfile) error {
	p, ok := profile.normalized()
	if !ok || key == nil || key.private == nil {
		return ErrDevice
	}
	var out guestProfileKeyResponse
	if err := c.call(ctx, http.MethodPost, guestProfileKeyPath, token, nil, &out); err != nil {
		return err
	}
	proof, ok := guestProfileMAC(key, out.ServerKey, out.Challenge, sha256.Sum256([]byte(token)), p)
	if !ok {
		return ErrService
	}
	return c.call(ctx, http.MethodPut, deviceProfilePath, token, profileReport{DeviceProfile: p, GuestProof: proof}, nil)
}
