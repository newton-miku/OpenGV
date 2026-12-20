package account

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"time"

	"golang.org/x/time/rate"
)

const (
	qrLoginMaxPending = 256
	qrLoginMaxBuckets = 2048
	qrLoginMaxTries   = 3
)

// The mux owns a queue per enabled Server. All state transitions, including
// the final durable login, share Server.mu with logout and password reset.
type qrLoginQueue struct {
	s        *Server
	requests map[string]*qrLoginRequest
	buckets  map[string]loginBucket
	sweepAt  time.Time
	create   *rate.Limiter
	slots    chan struct{}
	codeKey  [32]byte
}

type qrLoginRequest struct {
	name, install string // install is the directory key, never the raw secret
	peer          netip.Addr
	access        tokenHash
	expires       time.Time
	polls         *rate.Limiter
	state         QRLoginState

	// Only the first inspecting account login can decide. Neither a device
	// ID nor a later login from the same installation is interchangeable.
	reviewer     tokenHash
	reviewerPeer netip.Addr
	review       tokenHash
	targetID     string
	targetLogin  *storedLogin
	codeMAC      []byte
	tries        int
}

// EnableQRLogin is opt-in at startup. OpenServer alone serves no QR routes.
// Repeated calls keep the same queue and its rate limits.
func (s *Server) EnableQRLogin() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lock == nil || s.wallpapers == nil {
		return os.ErrClosed
	}
	probe := &http.Request{Method: http.MethodPost, URL: &url.URL{Path: qrLoginPrefix + "start"}}
	if h, pattern := s.mux.Handler(probe); pattern != "" {
		if _, registered := h.(*qrLoginQueue); registered {
			return nil
		}
		return os.ErrExist
	}
	q := &qrLoginQueue{
		s: s, requests: make(map[string]*qrLoginRequest), buckets: make(map[string]loginBucket),
		create: rate.NewLimiter(rate.Every(250*time.Millisecond), 16),
		slots:  make(chan struct{}, 32),
	}
	rand.Read(q.codeKey[:])
	s.mux.Handle("POST "+qrLoginPrefix+"{action}", q)
	return nil
}

// Bound work before reading any request. No network I/O under Server.mu.
func (q *qrLoginQueue) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	select {
	case q.slots <- struct{}{}:
		defer func() { <-q.slots }()
	default:
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	action := r.PathValue("action")
	req, status := readQRLoginRequest(r, action)
	if status != http.StatusOK {
		w.WriteHeader(status)
		return
	}
	q.s.mu.Lock()
	out, status := q.handleLocked(r, action, req)
	q.s.mu.Unlock()
	switch status {
	case http.StatusOK:
		writeJSON(w, out)
	case http.StatusForbidden:
		writeRiskBlocked(w)
	default:
		w.WriteHeader(status)
	}
}

type qrLoginInput struct {
	install, name    string
	id, review, code string
}

func readQRLoginRequest(r *http.Request, action string) (qrLoginInput, int) {
	var v qrLoginInput
	if r.TLS == nil {
		addr, err := netip.ParseAddrPort(r.RemoteAddr)
		if err != nil || !addr.Addr().IsLoopback() {
			return v, http.StatusBadRequest
		}
	}
	if r.URL.RawQuery != "" || r.URL.EscapedPath() != r.URL.Path ||
		len(r.Header.Values("Origin")) != 0 || len(r.Header.Values("Sec-Fetch-Site")) != 0 {
		return v, http.StatusBadRequest
	}
	if len(r.Header.Values("Content-Type")) != 1 || !resetJSONContent(r) || len(r.Header.Values("Content-Encoding")) != 0 {
		return v, http.StatusUnsupportedMediaType
	}
	fields := map[string]any{"requestId": &v.id}
	switch action {
	case "start":
		if len(r.Header.Values("Authorization")) != 0 {
			return v, http.StatusBadRequest
		}
		fields = map[string]any{"installation": &v.install, "deviceName": &v.name}
	case "approve", "reject":
		fields["reviewToken"] = &v.review
	case "redeem":
		fields["code"] = &v.code
	case "inspect", "poll", "cancel":
	default:
		return v, http.StatusNotFound
	}
	if r.ContentLength > maxRequest {
		return v, http.StatusRequestEntityTooLarge
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxRequest+1))
	if len(body) > maxRequest {
		return v, http.StatusRequestEntityTooLarge
	}
	if err != nil || !decodeRiskFields(body, fields) || len(fields) != 0 {
		return v, http.StatusBadRequest
	}
	if action == "start" {
		name, ok := qrDeviceName(v.name)
		if !ok || !ValidSecret(v.install) {
			return v, http.StatusBadRequest
		}
		v.name, v.install = name, bindingKey(v.install)
	} else if _, ok := webIDBoxRaw(v.id, 16); !ok {
		return v, http.StatusBadRequest
	}
	return v, http.StatusOK
}

func (q *qrLoginQueue) reap(now time.Time) {
	if now.Before(q.sweepAt) {
		return
	}
	q.sweepAt = now.Add(5 * time.Second)
	for id, p := range q.requests {
		if !now.Before(p.expires) {
			delete(q.requests, id)
		}
	}
	for key, b := range q.buckets {
		if now.Sub(b.seen) >= qrLoginTTL {
			delete(q.buckets, key)
		}
	}
}

func (q *qrLoginQueue) allow(now time.Time, key string, every time.Duration, burst int) bool {
	if _, known := q.buckets[key]; !known && len(q.buckets) >= qrLoginMaxBuckets {
		return false
	}
	return allowLoginBucket(q.buckets, key, now, rate.Every(every), burst)
}

func (q *qrLoginQueue) handleLocked(r *http.Request, action string, v qrLoginInput) (any, int) {
	s := q.s
	if s.wallpapers == nil || r.Context().Err() != nil {
		return nil, http.StatusGone
	}
	now, peer := s.now(), s.riskPeerIP(r)
	if !peer.IsValid() {
		return nil, http.StatusForbidden
	}
	q.reap(now)
	if !q.allow(now, "ip:"+peer.String(), 50*time.Millisecond, 40) {
		return nil, http.StatusTooManyRequests
	}
	if action == "start" {
		return q.startLocked(now, peer, v)
	}
	p := q.requests[v.id]
	if p != nil && !now.Before(p.expires) {
		delete(q.requests, v.id)
		p = nil
	}
	switch action {
	case "inspect", "approve", "reject":
		return q.phoneLocked(r, now, peer, action, v, p)
	default:
		return q.desktopLocked(r, now, peer, action, v, p)
	}
}

func (q *qrLoginQueue) startLocked(now time.Time, peer netip.Addr, v qrLoginInput) (any, int) {
	if q.s.risk.denied(now, riskSubject{peer: peer}, true) {
		return nil, http.StatusForbidden
	}
	if len(q.requests) >= qrLoginMaxPending || !q.allow(now, "start:"+peer.String(), 10*time.Second, 6) || !q.create.AllowN(now, 1) {
		return nil, http.StatusTooManyRequests
	}
	count := 0
	for _, p := range q.requests {
		if p.install == v.install && now.Before(p.expires) {
			count++
		}
	}
	if count >= 2 {
		return nil, http.StatusTooManyRequests
	}
	var nonce [16]byte
	rand.Read(nonce[:])
	id, access := base64.RawURLEncoding.EncodeToString(nonce[:]), NewSecret()
	if q.requests[id] != nil {
		return nil, http.StatusServiceUnavailable
	}
	p := &qrLoginRequest{
		name: v.name, install: v.install, peer: peer, access: sha256.Sum256([]byte(access)),
		expires: now.Add(qrLoginTTL), polls: rate.NewLimiter(rate.Every(time.Second), 3), state: QRLoginPending,
	}
	q.requests[id] = p
	return map[string]any{"requestId": id, "accessToken": access, "expiresAt": p.expires.UTC()}, http.StatusOK
}

func (q *qrLoginQueue) phoneLocked(r *http.Request, now time.Time, peer netip.Addr, action string, v qrLoginInput, p *qrLoginRequest) (any, int) {
	s := q.s
	key, a, ok := s.authorize(r, now) // no guest leases or admin sessions
	if !ok {
		return nil, http.StatusUnauthorized
	}
	if !q.allow(now, "account:"+a.device.username, 2*time.Second, 12) {
		return nil, http.StatusTooManyRequests
	}
	if s.guardRequestLocked(r, now, key, a) {
		return nil, http.StatusForbidden
	}
	if p == nil || p.state != QRLoginPending || p.install == a.device.installation {
		return nil, http.StatusGone
	}
	if action == "inspect" {
		if p.reviewer != (tokenHash{}) {
			return nil, http.StatusGone
		}
		target := s.data.Users[a.device.username].Devices[p.install]
		p.reviewer, p.reviewerPeer = key, peer
		p.targetID, p.targetLogin = target.ID, target.Login
	} else {
		review := sha256.Sum256([]byte(v.review))
		if p.reviewer != key || p.reviewerPeer != peer || !ValidSecret(v.review) || !hmac.Equal(p.review[:], review[:]) {
			return nil, http.StatusGone
		}
	}
	if status := q.checkReviewLocked(now, p, a); status != http.StatusOK {
		delete(q.requests, v.id)
		return nil, status
	}
	switch action {
	case "inspect":
		review := NewSecret()
		p.review = sha256.Sum256([]byte(review))
		return map[string]any{"deviceName": p.name, "expiresAt": p.expires.UTC(), "reviewToken": review}, http.StatusOK
	case "reject":
		// Retain only what is needed for a single terminal poll.
		*p = qrLoginRequest{peer: p.peer, access: p.access, expires: p.expires, polls: p.polls, state: QRLoginRejected}
		return nil, http.StatusNoContent
	case "approve":
		code := newResetCode()
		p.state, p.review = QRLoginApproved, tokenHash{}
		p.codeMAC = resetMAC(q.codeKey, v.id, code)
		return map[string]string{"code": code}, http.StatusOK
	}
	return nil, http.StatusBadRequest
}

// Recheck both live indexes and the durable grant. A logout, replacement
// or removal of an existing destination since inspection also wins over an
// older pending request. Inventory updates preserve the storedLogin pointer.
func (q *qrLoginQueue) checkReviewLocked(now time.Time, p *qrLoginRequest, a activeSession) int {
	s := q.s
	if key, bound := s.byDevice[a.device]; !bound || key != p.reviewer || !now.Before(a.expires) {
		return http.StatusGone
	}
	devices := s.data.Users[a.device.username].Devices
	phone, target := devices[a.device.installation], devices[p.install]
	if phone.Login == nil || !phone.Login.ExpiresAt.Equal(a.expires) ||
		target.ID != p.targetID || target.Login != p.targetLogin {
		return http.StatusGone
	}
	if key, valid := phone.Login.key(); !valid || key != p.reviewer {
		return http.StatusGone
	}
	if s.riskDeniesTokenLocked(now, p.reviewer, a) ||
		s.risk.denied(now, riskSubject{account: a.device.username, device: phone.ID, peer: p.reviewerPeer}, true) ||
		s.risk.denied(now, riskSubject{account: a.device.username, device: target.ID, peer: p.peer}, true) {
		return http.StatusForbidden
	}
	return http.StatusOK
}

func (q *qrLoginQueue) desktopLocked(r *http.Request, now time.Time, peer netip.Addr, action string, v qrLoginInput, p *qrLoginRequest) (any, int) {
	key, ok := bearer(r)
	if !ok || p == nil || !hmac.Equal(key[:], p.access[:]) || peer != p.peer {
		return nil, http.StatusGone
	}
	if action == "cancel" {
		delete(q.requests, v.id)
		return nil, http.StatusNoContent
	}
	if action == "poll" && !p.polls.AllowN(now, 1) {
		return nil, http.StatusTooManyRequests
	}
	s := q.s
	var source activeSession
	if p.reviewer != (tokenHash{}) {
		// A desktop ticket must not act as a phone bearer. Resolve the
		// original login read-only; a missing session fails closed below.
		source = s.sessions[p.reviewer]
		if status := q.checkReviewLocked(now, p, source); status != http.StatusOK {
			delete(q.requests, v.id)
			return nil, status
		}
	} else if s.risk.denied(now, riskSubject{peer: peer}, true) {
		delete(q.requests, v.id)
		return nil, http.StatusForbidden
	}
	if action == "poll" {
		if p.state == QRLoginRejected {
			delete(q.requests, v.id)
		}
		return map[string]QRLoginState{"state": p.state}, http.StatusOK
	}
	if action != "redeem" || p.state != QRLoginApproved || source.device.username == "" {
		return nil, http.StatusGone
	}
	if !validResetCode(v.code) || !hmac.Equal(p.codeMAC, resetMAC(q.codeKey, v.id, v.code)) {
		p.tries++
		if p.tries >= qrLoginMaxTries {
			delete(q.requests, v.id)
			return nil, http.StatusGone
		}
		return nil, http.StatusUnprocessableEntity
	}
	// Consume before committing; failure (even a lost response) is not
	// replayable. No session existed when the phone clicked approve.
	delete(q.requests, v.id)
	en := enrollment{source.device.username, p.install}
	return s.issueDeviceLoginLocked(now, peer, en, p.name, source.expires)
}
