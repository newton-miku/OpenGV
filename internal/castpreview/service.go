// Package castpreview exchanges the SDP for one explicitly approved video share.
// It never captures a display, opens a media socket, or stores sessions on disk.
package castpreview

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	ticketBytes  = 32
	inviteTTL    = 5 * time.Minute
	heartbeatTTL = 150 * time.Second
	activeTTL    = 2 * time.Hour
)

// Service owns at most one round. Both handlers must reference the same instance.
// Mount OwnerAPI only on the local owner listener, ViewerAPI on the viewing listener.
// Neither handler replaces the caller's TLS and Host checks.
type Service struct {
	owner     [sha256.Size]byte
	viewerURL string

	mu      sync.Mutex
	current round
	timer   *time.Timer
}

// New expects a high-entropy owner token and the configured, fragment-free watch URL.
// An empty token disables owner access; an invalid URL disables invitation creation.
func New(ownerToken string, viewerURL string) *Service {
	s := &Service{owner: sha256.Sum256([]byte(ownerToken))}
	if validViewerURL(viewerURL) {
		s.viewerURL = viewerURL
	}
	return s
}

// The custom pairing URI is data, never a dial target. Use the same narrow wire
// grammar as castpair; the viewer gateway performs full X.509/peer validation.
func validViewerURL(text string) bool {
	if len(text) > (16<<10)-len("#invite=")-base64.RawURLEncoding.EncodedLen(ticketBytes) {
		return false
	}
	if rest, ok := strings.CutPrefix(text, "ogvcast://"); ok {
		authority, cert, found := strings.Cut(rest, "/watch?cert=")
		if !found || cert == "" {
			return false
		}
		dst, err := netip.ParseAddrPort(authority)
		if err != nil || !dst.Addr().Is4() || !dst.Addr().IsPrivate() || dst.Port() == 0 || dst.String() != authority {
			return false
		}
		enc := base64.RawURLEncoding.Strict()
		der, err := enc.DecodeString(cert)
		return err == nil && len(der) != 0 && enc.EncodeToString(der) == cert
	}
	u, err := url.Parse(text)
	if err != nil || u.Hostname() == "" || u.User != nil || u.EscapedPath() != "/watch" || strings.ContainsAny(text, "?#") {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	if u.Scheme != "http" {
		return false
	}
	if strings.EqualFold(u.Hostname(), "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(u.Hostname())
	return err == nil && addr.IsLoopback()
}

const (
	idle    = "idle"
	invited = "invite"
	pending = "pending"
	live    = "live"
)

// An empty id means idle. Drop the whole value on stop/expiry, including both SDPs.
// Only digests of the invite and lease are retained after their issuing response.
type round struct {
	id, phase                    string
	invite, lease                [sha256.Size]byte
	name, offer, answer          string
	limit, ownerSeen, viewerSeen time.Time
}

func (r round) deadline() time.Time {
	deadline := r.limit
	if r.phase == pending || r.phase == live {
		if d := r.ownerSeen.Add(heartbeatTTL); d.Before(deadline) {
			deadline = d
		}
		if d := r.viewerSeen.Add(heartbeatTTL); d.Before(deadline) {
			deadline = d
		}
	}
	return deadline
}

func (s *Service) clearLocked() {
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	s.current = round{}
}

func (s *Service) expireLocked(now time.Time) {
	if s.current.id != "" && !now.Before(s.current.deadline()) {
		s.clearLocked()
	}
}

// The timer releases SDP even if both browsers disappear. Requests also check the
// deadline synchronously: a delayed timer must never extend a ticket. A callback
// already queued for an earlier round may not touch its replacement.
func (s *Service) armLocked() {
	d := time.Until(s.current.deadline())
	if s.timer != nil {
		s.timer.Reset(d)
		return
	}
	id := s.current.id
	s.timer = time.AfterFunc(d, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.current.id != id {
			return
		}
		s.expireLocked(time.Now())
		if s.current.id != "" {
			s.armLocked()
		}
	})
}

// Each viewer credential is exactly 32 random bytes, unpadded URL-safe base64.
func newTicket() string {
	var raw [ticketBytes]byte
	rand.Read(raw[:])
	return base64.RawURLEncoding.EncodeToString(raw[:])
}

func validTicket(token string) bool {
	if len(token) != base64.RawURLEncoding.EncodedLen(ticketBytes) {
		return false
	}
	var raw [ticketBytes]byte
	n, err := base64.RawURLEncoding.Strict().Decode(raw[:], []byte(token))
	return err == nil && n == len(raw)
}

type credential uint8

const (
	ownerKey credential = iota
	inviteKey
	leaseKey
)

func (s *Service) authorizedLocked(kind credential, key [sha256.Size]byte) bool {
	var expected [sha256.Size]byte
	switch kind {
	case ownerKey:
		expected = s.owner
	case inviteKey:
		if s.current.phase != invited {
			return false
		}
		expected = s.current.invite
	case leaseKey:
		if s.current.phase != pending && s.current.phase != live {
			return false
		}
		expected = s.current.lease
	default:
		return false
	}
	return subtle.ConstantTimeCompare(expected[:], key[:]) == 1
}

func (s *Service) authorized(kind credential, key [sha256.Size]byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expireLocked(time.Now())
	return s.authorizedLocked(kind, key)
}

// apply is the linearization point: authenticate again after reading the body, and
// compare the requested round while holding the same lock as the state change.
// Return detached response values; a slow HTTP reader must not hold the mutex.
func (s *Service) apply(path string, kind credential, key [sha256.Size]byte, body map[string]string) (any, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	s.expireLocked(now)
	if !s.authorizedLocked(kind, key) {
		return nil, http.StatusForbidden
	}
	r := &s.current
	if requested, ok := body["round"]; ok && (r.id == "" || r.id != requested) {
		return nil, http.StatusConflict
	}
	switch path {
	case "/api/owner/state":
		if r.id == "" {
			return map[string]string{"phase": idle, "round": ""}, http.StatusOK
		}
		state := map[string]string{"phase": r.phase, "round": r.id}
		if r.phase == pending || r.phase == live {
			r.ownerSeen = now
			s.armLocked()
			state["viewerName"] = r.name
		}
		if r.phase == pending {
			state["offer"] = r.offer
		}
		return state, http.StatusOK
	case "/api/owner/invite":
		if r.phase == pending || r.phase == live {
			return nil, http.StatusConflict
		}
		if s.viewerURL == "" {
			return nil, http.StatusInternalServerError
		}
		s.clearLocked()
		token := newTicket()
		*r = round{id: rand.Text(), phase: invited, invite: sha256.Sum256([]byte(token)), limit: now.Add(inviteTTL)}
		s.armLocked()
		return map[string]string{"round": r.id, "invite": token, "viewerURL": s.viewerURL}, http.StatusOK
	case "/api/view/join":
		token := newTicket()
		r.phase, r.name, r.offer = pending, body["name"], body["sdp"]
		r.invite, r.lease = [sha256.Size]byte{}, sha256.Sum256([]byte(token))
		r.limit, r.ownerSeen, r.viewerSeen = now.Add(activeTTL), now, now
		s.armLocked()
		return map[string]string{"round": r.id, "lease": token}, http.StatusOK
	case "/api/view/state":
		r.viewerSeen = now
		s.armLocked()
		state := map[string]string{"phase": r.phase, "round": r.id}
		if r.phase == live {
			state["answer"] = r.answer
		}
		return state, http.StatusOK
	case "/api/owner/answer":
		if r.phase != pending {
			return nil, http.StatusConflict
		}
		r.phase, r.answer, r.offer = live, body["sdp"], ""
		r.ownerSeen = now
		s.armLocked()
	case "/api/owner/stop", "/api/view/stop":
		s.clearLocked()
	default:
		return nil, http.StatusNotFound
	}
	return map[string]bool{"ok": true}, http.StatusOK
}
