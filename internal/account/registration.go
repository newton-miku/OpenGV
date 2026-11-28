package account

import (
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"time"

	"golang.org/x/time/rate"
)

// Self-registration admits a few attempts per client IP (behind the trusted
// loopback proxy, the X-Real-IP it sets) so one source cannot fill the
// account directory. The bucket table is bounded by resetting when full.
const (
	registerEvery    = time.Minute
	registerBurst    = 3
	maxRegisterPeers = 4096
)

func (s *Server) allowRegister(r *http.Request) bool {
	peer := s.riskPeerIP(r).String()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.registerPeers == nil || len(s.registerPeers) >= maxRegisterPeers {
		s.registerPeers = make(map[string]loginBucket)
	}
	return allowLoginBucket(s.registerPeers, peer, s.now(), rate.Every(registerEvery), registerBurst)
}

func writeRegisterError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	writeJSON(w, map[string]string{"code": code, "message": message})
}

// OpenRegistration enables the self-service POST /v1/register endpoint. Only
// call this after the server is fully constructed; there is no shutdown toggle.
func (s *Server) OpenRegistration() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.allowRegistration = true
}

// ConfigureCaptcha sets the Aliyun ESA captcha credentials that must be satisfied
// on every self-registration request. Call before serving; a zero CaptchaConfig
// (empty SceneID) disables captcha enforcement.
func (s *Server) ConfigureCaptcha(cfg CaptchaConfig) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.captchaConfig = cfg
}

// handleRegister lets any caller create a new account when the server operator
// has explicitly enabled self-registration. It is intentionally separate from
// the admin-only POST /v1/admin/accounts route so the two paths can have
// different rate-limiting and audit trails in the future.
func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	allowed := s.allowRegistration
	s.mu.RUnlock()
	if !allowed {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || media != "application/json" {
		w.WriteHeader(http.StatusUnsupportedMediaType)
		return
	}
	var req RegisterRequest
	if !readAccountJSON(w, r, &req, maxRequest) {
		return
	}
	if !s.allowRegister(r) {
		writeRegisterError(w, http.StatusTooManyRequests, "rate_limited", "注册过于频繁，请稍后再试")
		return
	}
	// Captcha enforcement: when a SceneID is configured, every registration
	// request must carry a valid CaptchaVerifyParam token from the browser widget.
	s.mu.RLock()
	ccfg := s.captchaConfig
	s.mu.RUnlock()
	if ccfg.SceneID != "" {
		if err := verifyCaptcha(ccfg, req.CaptchaToken); err != nil {
			writeRegisterError(w, http.StatusTooManyRequests, "captcha_failed", "人机验证未通过，请重试")
			return
		}
	}
	// Validate that the submitted username is a well-formed email at an allowed
	// provider. Return a clear 422 so the client can surface a helpful hint;
	// we do NOT use the opaque path here because the error is the user's input.
	u, uok := normalizeUsername(req.Username)
	if !uok || !validRegistrationEmail(u) {
		writeRegisterError(w, http.StatusUnprocessableEntity, "invalid_email", ErrRegistrationEmail.Error())
		return
	}
	if !validAccountPassword(req.Password) {
		writeRegisterError(w, http.StatusUnprocessableEntity, "invalid_password", ErrRegistrationPassword.Error())
		return
	}
	// 201 on success; the client then logs in. A taken address and a full
	// directory share one 409 so the directory size is not disclosed; the
	// per-IP limit above bounds address probing.
	switch err := s.AddUser(u, req.Password); {
	case err == nil:
		w.WriteHeader(http.StatusCreated)
	case errors.Is(err, errInvalidAccount):
		writeRegisterError(w, http.StatusUnprocessableEntity, "invalid_account", ErrRegistrationInput.Error())
	default:
		w.WriteHeader(http.StatusConflict)
	}
}

// handleRegisterMeta returns JSON metadata about self-registration so the client
// can discover whether captcha is required before showing the register form.
// Response: {"open": bool, "captchaSceneId": string | null}
func (s *Server) handleRegisterMeta(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	open := s.allowRegistration
	sceneID := s.captchaConfig.SceneID
	resetOn := s.reset.mailer != nil
	s.mu.RUnlock()
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	var meta struct {
		Open           bool    `json:"open"`
		CaptchaSceneID *string `json:"captchaSceneId"`
		PasswordReset  bool    `json:"passwordReset"`
	}
	meta.Open, meta.PasswordReset = open, resetOn
	if sceneID != "" {
		meta.CaptchaSceneID = &sceneID
	}
	json.NewEncoder(w).Encode(meta)
}
