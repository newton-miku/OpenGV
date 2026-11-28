package account

import "net/http"

// prepareAdminLogin shares throttling and credential selection across Basic,
// API and form login. Never wait for a KDF slot while holding the account
// lock. The caller must compare the candidate under mu before granting access.
func (s *Server) prepareAdminLogin(r *http.Request, username, password string) (adminPasswordProof, int) {
	u, valid := normalizeUsername(username)
	s.mu.Lock()
	if s.adminUser == "" {
		s.mu.Unlock()
		return adminPasswordProof{}, http.StatusUnauthorized
	}
	if !s.allowLogin(loginPeer(r.RemoteAddr), "admin:"+s.adminUser, s.now()) {
		s.mu.Unlock()
		return adminPasswordProof{}, http.StatusTooManyRequests
	}
	rec := s.adminRotated
	if !valid || u != s.adminUser || (rec != nil && !validAdminPassword(password)) {
		s.mu.Unlock()
		return adminPasswordProof{}, http.StatusUnauthorized
	}
	if rec != nil {
		if !s.adminPasswordGate.TryLock() {
			s.mu.Unlock()
			return adminPasswordProof{}, http.StatusTooManyRequests
		}
		defer s.adminPasswordGate.Unlock()
	}
	s.mu.Unlock()
	return deriveAdminPasswordProof(u, password, rec), http.StatusOK
}

func (s *Server) startAdminSession(r *http.Request, username, password string, web bool) (AdminLoginResponse, int) {
	proof, status := s.prepareAdminLogin(r, username, password)
	if status != http.StatusOK {
		return AdminLoginResponse{}, status
	}
	defer clear(proof.key)
	s.mu.Lock()
	defer s.mu.Unlock()
	if !proof.matchesLocked(s) {
		return AdminLoginResponse{}, http.StatusUnauthorized
	}
	now := s.now()
	token, err := generateAdminToken()
	if err != nil {
		return AdminLoginResponse{}, http.StatusInternalServerError
	}
	key, err := hashAdminToken(token)
	if err != nil {
		return AdminLoginResponse{}, http.StatusInternalServerError
	}
	for k, v := range s.adminSessions {
		if !now.Before(v.expires) {
			delete(s.adminSessions, k)
		}
	}
	if web {
		if old, ok := adminCookieKey(r); ok && s.adminSessions[old].web {
			delete(s.adminSessions, old)
		}
	}
	expires := now.Add(s.adminSessionsTTL)
	s.adminSessions[key] = adminSession{expires: expires, web: web}
	return AdminLoginResponse{Token: token, ExpiresAt: expires}, http.StatusOK
}

func (s *Server) checkAdminSession(key adminSessionKey, web, revoke bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.checkAdminSessionLocked(key, web, revoke)
}

func (s *Server) checkAdminSessionLocked(key adminSessionKey, web, revoke bool) bool {
	session, ok := s.adminSessions[key]
	if !ok || session.web != web {
		return false
	}
	valid := s.now().Before(session.expires)
	if !valid || revoke {
		delete(s.adminSessions, key)
	}
	return valid
}

// An explicit but invalid Authorization header must not fall back to a cookie.
func (s *Server) requireAdmin(w http.ResponseWriter, r *http.Request) bool {
	switch headers := r.Header.Values("Authorization"); len(headers) {
	case 0:
		if s.adminBrowserSession(r) {
			return true
		}
	case 1:
		if key, ok := adminBearerToken(headers); ok && s.checkAdminSession(key, false, false) {
			return true
		}
		if _, _, basic := r.BasicAuth(); basic && s.adminAuthorized(r) {
			return true
		}
	}
	w.WriteHeader(http.StatusUnauthorized)
	return false
}
