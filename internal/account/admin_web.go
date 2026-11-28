package account

import (
	_ "embed"
	"errors"
	"io"
	"mime"
	"net/http"
	"time"
)

//go:embed admin_login.html
var adminLoginHTML string

//go:embed admin.html
var adminDashboardHTML string

//go:embed admin.css
var adminCSS string

//go:embed admin.js
var adminJS string

// Path=/ is required for the same session to cover /admin and /v1/admin.
// The __Host- prefix prevents sibling domains from overriding the cookie.
const adminCookieName = "__Host-opengv-admin"

func adminCookieKey(r *http.Request) (adminSessionKey, bool) {
	cookies := r.CookiesNamed(adminCookieName)
	if len(cookies) != 1 {
		return adminSessionKey{}, false
	}
	key, err := hashAdminToken(cookies[0].Value)
	return key, err == nil
}

func (s *Server) adminBrowserSession(r *http.Request) bool {
	key, ok := adminCookieKey(r)
	return ok && s.checkAdminSession(key, true, false)
}

func writeAdminCookie(w http.ResponseWriter, value string, expires time.Time, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: adminCookieName, Value: value, Path: "/", Secure: true, HttpOnly: true,
		SameSite: http.SameSiteStrictMode, Expires: expires.UTC(), MaxAge: maxAge,
	})
}

func adminAssetHeaders(w http.ResponseWriter, mediaType string) {
	w.Header().Set("Content-Type", mediaType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
}

func writeAdminAsset(w http.ResponseWriter, mediaType, asset string) {
	adminAssetHeaders(w, mediaType)
	_, _ = io.WriteString(w, asset)
}

func (s *Server) registerAdminWeb() {
	csrf := http.NewCrossOriginProtection()
	s.mux.HandleFunc("GET /admin/{$}", func(w http.ResponseWriter, r *http.Request) {
		if s.adminBrowserSession(r) {
			http.Redirect(w, r, "/admin/dashboard", http.StatusSeeOther)
			return
		}
		writeAdminAsset(w, "text/html; charset=utf-8", adminLoginHTML)
	})
	s.mux.HandleFunc("GET /admin/dashboard", func(w http.ResponseWriter, r *http.Request) {
		if !s.adminBrowserSession(r) {
			http.Redirect(w, r, "/admin/", http.StatusSeeOther)
			return
		}
		writeAdminAsset(w, "text/html; charset=utf-8", adminDashboardHTML)
	})
	s.mux.HandleFunc("GET /admin/vendor/{asset...}", adminVendorAsset)
	s.mux.HandleFunc("GET /admin/admin.css", func(w http.ResponseWriter, _ *http.Request) {
		writeAdminAsset(w, "text/css; charset=utf-8", adminCSS)
	})
	s.mux.HandleFunc("GET /admin/admin.js", func(w http.ResponseWriter, _ *http.Request) {
		writeAdminAsset(w, "text/javascript; charset=utf-8", adminJS)
	})
	s.mux.Handle("POST /admin/login", csrf.Handler(http.HandlerFunc(s.adminFormLogin)))
	s.mux.Handle("POST /admin/logout", csrf.Handler(http.HandlerFunc(s.adminFormLogout)))
}

func (s *Server) adminFormLogin(w http.ResponseWriter, r *http.Request) {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/x-www-form-urlencoded" {
		w.WriteHeader(http.StatusUnsupportedMediaType)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	if err := r.ParseForm(); err != nil {
		var sizeErr *http.MaxBytesError
		if errors.As(err, &sizeErr) {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
		} else {
			w.WriteHeader(http.StatusBadRequest)
		}
		return
	}
	user, pass := r.PostForm["username"], r.PostForm["password"]
	if r.URL.RawQuery != "" || len(user) != 1 || len(pass) != 1 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	session, status := s.startAdminSession(r, user[0], pass[0], true)
	switch status {
	case http.StatusOK:
		writeAdminCookie(w, session.Token, session.ExpiresAt, int(s.adminSessionsTTL/time.Second))
		http.Redirect(w, r, "/admin/dashboard", http.StatusSeeOther)
	case http.StatusUnauthorized:
		http.Redirect(w, r, "/admin/?error=invalid", http.StatusSeeOther)
	case http.StatusTooManyRequests:
		w.Header().Set("Retry-After", "10")
		http.Error(w, "登录尝试过于频繁，请稍后重试。", status)
	default:
		w.WriteHeader(status)
	}
}

func (s *Server) adminFormLogout(w http.ResponseWriter, r *http.Request) {
	if key, ok := adminCookieKey(r); ok {
		s.checkAdminSession(key, true, true)
	}
	writeAdminCookie(w, "", time.Unix(1, 0), -1)
	http.Redirect(w, r, "/admin/", http.StatusSeeOther)
}
