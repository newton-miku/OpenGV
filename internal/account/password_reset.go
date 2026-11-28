package account

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"log"
	"maps"
	"mime"
	"net/http"
	"strings"
	"time"

	"golang.org/x/time/rate"
)

// Mailer delivers one plain-text message. Implementations must be safe for
// concurrent use and honour ctx.
type Mailer interface {
	Send(ctx context.Context, to, subject, body string) error
}

const (
	resetCodeTTL     = 10 * time.Minute
	resetResendAfter = time.Minute
	resetMaxAttempts = 5
	resetMaxPerHour  = 5
	resetMaxPending  = 1024
	resetSendTimeout = 30 * time.Second
	maxResetPeers    = 4096
)

const resetMailSubject = "OpenGV 密码重置验证码"

// resetPending is one account's outstanding e-mail code. Only an HMAC of the
// code under a per-code random key is kept, in memory; a restart voids codes.
type resetPending struct {
	key      [32]byte
	mac      []byte // nil once used, exhausted or never issued
	expires  time.Time
	sent     time.Time
	attempts int
	window   time.Time // start of the hourly send window
	sends    int
}

type passwordReset struct {
	mailer  Mailer
	pending map[string]*resetPending
	peers   map[string]loginBucket
}

type passwordForgotRequest struct {
	Username string `json:"username"`
}

type passwordResetRequest struct {
	Username string `json:"username"`
	Code     string `json:"code"`
	Password string `json:"password"`
}

// ConfigurePasswordReset enables e-mailed codes for forgotten passwords. Call
// before serving; nil keeps the feature off and both routes answer 404.
func (s *Server) ConfigurePasswordReset(m Mailer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reset.mailer = m
}

func resetMAC(key [32]byte, username, code string) []byte {
	h := hmac.New(sha256.New, key[:])
	h.Write([]byte(username + "\n" + code))
	return h.Sum(nil)
}

func newResetCode() string {
	var b [4]byte
	rand.Read(b[:])
	return fmt.Sprintf("%06d", binary.BigEndian.Uint32(b[:])%1000000)
}

func validResetCode(code string) bool {
	if len(code) != 6 {
		return false
	}
	for i := range len(code) {
		if code[i] < '0' || code[i] > '9' {
			return false
		}
	}
	return true
}

func resetJSONContent(r *http.Request) bool {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && media == "application/json"
}

// allowResetPeerLocked bounds both routes per client IP; kind keeps sending
// and guessing in separate buckets. The caller holds s.mu.
func (s *Server) allowResetPeerLocked(r *http.Request, kind string, now time.Time, every time.Duration, burst int) bool {
	if s.reset.peers == nil || len(s.reset.peers) >= maxResetPeers {
		s.reset.peers = make(map[string]loginBucket)
	}
	return allowLoginBucket(s.reset.peers, kind+"|"+s.riskPeerIP(r).String(), now, rate.Every(every), burst)
}

// issueResetCodeLocked returns a fresh code to mail, or "" when the account is
// unknown, was mailed less than a minute ago or is over its hourly quota.
// Callers answer 202 either way so registered addresses are not disclosed.
func (s *Server) issueResetCodeLocked(u string, now time.Time) string {
	q := &s.reset
	if q.pending == nil {
		q.pending = make(map[string]*resetPending)
	}
	for name, p := range q.pending {
		if now.After(p.expires) && now.Sub(p.window) >= time.Hour {
			delete(q.pending, name)
		}
	}
	if _, ok := s.data.Users[u]; !ok {
		return ""
	}
	p := q.pending[u]
	if p == nil {
		if len(q.pending) >= resetMaxPending {
			return ""
		}
		p = &resetPending{window: now}
		q.pending[u] = p
	}
	if now.Sub(p.window) >= time.Hour {
		p.window, p.sends = now, 0
	}
	if (!p.sent.IsZero() && now.Sub(p.sent) < resetResendAfter) || p.sends >= resetMaxPerHour {
		return ""
	}
	code := newResetCode()
	rand.Read(p.key[:])
	p.mac = resetMAC(p.key, u, code)
	p.expires, p.sent, p.attempts = now.Add(resetCodeTTL), now, 0
	p.sends++
	return code
}

func (s *Server) handlePasswordForgot(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	m := s.reset.mailer
	s.mu.RUnlock()
	if m == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if !resetJSONContent(r) {
		w.WriteHeader(http.StatusUnsupportedMediaType)
		return
	}
	var req passwordForgotRequest
	if !readAccountJSON(w, r, &req, maxRequest) {
		return
	}
	u, ok := normalizeUsername(req.Username)
	ok = ok && validRegistrationEmail(u)
	s.mu.Lock()
	now := s.now()
	allowed := s.allowResetPeerLocked(r, "send", now, time.Minute, 3)
	var code string
	if allowed && ok {
		code = s.issueResetCodeLocked(u, now)
	}
	s.mu.Unlock()
	switch {
	case !allowed:
		writeRegisterError(w, http.StatusTooManyRequests, "rate_limited", "操作过于频繁，请稍后再试")
		return
	case !ok:
		writeRegisterError(w, http.StatusUnprocessableEntity, "invalid_email", ErrRegistrationEmail.Error())
		return
	}
	if code != "" {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), resetSendTimeout)
			defer cancel()
			if err := m.Send(ctx, u, resetMailSubject, resetMailBody(u, code)); err != nil {
				log.Printf("password reset mail to %s failed: %v", mailDomain(u), err)
			}
		}()
	}
	w.WriteHeader(http.StatusAccepted)
}

func (s *Server) handlePasswordReset(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	m := s.reset.mailer
	s.mu.RUnlock()
	if m == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if !resetJSONContent(r) {
		w.WriteHeader(http.StatusUnsupportedMediaType)
		return
	}
	var req passwordResetRequest
	if !readAccountJSON(w, r, &req, maxRequest) {
		return
	}
	if !validAccountPassword(req.Password) {
		writeRegisterError(w, http.StatusUnprocessableEntity, "invalid_password", ErrRegistrationPassword.Error())
		return
	}
	u, ok := normalizeUsername(req.Username)
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if !s.allowResetPeerLocked(r, "verify", now, 10*time.Second, 10) {
		writeRegisterError(w, http.StatusTooManyRequests, "rate_limited", "操作过于频繁，请稍后再试")
		return
	}
	p := s.reset.pending[u]
	if !ok || !validResetCode(req.Code) || p == nil || p.mac == nil || !now.Before(p.expires) {
		writeRegisterError(w, http.StatusBadRequest, "invalid_code", ErrResetCode.Error())
		return
	}
	p.attempts++
	if p.attempts > resetMaxAttempts {
		p.mac = nil
		writeRegisterError(w, http.StatusBadRequest, "invalid_code", ErrResetCode.Error())
		return
	}
	if !hmac.Equal(p.mac, resetMAC(p.key, u, req.Code)) {
		writeRegisterError(w, http.StatusBadRequest, "invalid_code", ErrResetCode.Error())
		return
	}
	user, exists := s.data.Users[u]
	if !exists {
		p.mac = nil
		writeRegisterError(w, http.StatusBadRequest, "invalid_code", ErrResetCode.Error())
		return
	}
	next := newStoredUser(req.Password)
	if len(user.Devices) > 0 {
		next.Devices = maps.Clone(user.Devices)
	}
	for id, d := range next.Devices {
		d.Login = nil // remembered logins die with the old password
		next.Devices[id] = d
	}
	if err := s.save(s.data.withUser(u, next)); err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	delete(s.reset.pending, u)
	for id := range user.Devices {
		s.dropDeviceLoginLocked(enrollment{u, id})
	}
	w.WriteHeader(http.StatusNoContent)
}

func resetMailBody(username, code string) string {
	return "你好，\n\n你正在重置 OpenGV 账户 " + username + " 的密码。验证码：\n\n    " + code +
		"\n\n验证码 10 分钟内有效，只能使用一次。请勿把验证码告诉任何人，OpenGV 不会以任何方式向你索要验证码。\n\n" +
		"如果不是你本人操作，请忽略本邮件，密码不会改变。\n\n—— OpenGV\n此邮件由系统自动发送，请勿直接回复。\n"
}

// mailDomain keeps logs free of full addresses.
func mailDomain(addr string) string {
	if at := strings.LastIndexByte(addr, '@'); at >= 0 {
		return "*" + addr[at:]
	}
	return "*"
}
