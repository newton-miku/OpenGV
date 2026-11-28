package main

import (
	"embed"
	"net"
	"net/http"
	"strings"
)

//go:embed start.html start.js start.css web/*
var pages embed.FS

func filtered(host string, subnet *net.IPNet, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; media-src 'self' blob:; img-src 'self' data:; form-action 'none'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'")
		cap := "()"
		if subnet == nil && r.URL.Path == "/share" {
			cap = "(self)"
		}
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), display-capture="+cap)
		// No proxy headers are trusted. Do not expose either site via a catch-all Host.
		remote, _, e := net.SplitHostPort(r.RemoteAddr)
		ip := net.ParseIP(remote)
		if e != nil || ip == nil || !strings.EqualFold(r.Host, host) || (subnet == nil && !ip.IsLoopback()) || (subnet != nil && (ip.To4() == nil || !ip.IsPrivate() || !subnet.Contains(ip))) {
			http.Error(w, "访问地址不匹配", 403)
			return
		}
		if r.URL.RawQuery != "" || r.URL.ForceQuery || r.URL.RawPath != "" {
			http.NotFound(w, r)
			return
		}
		h.ServeHTTP(w, r)
	})
}

func viewerSite(ep endpoint, api http.Handler) http.Handler {
	return filtered(ep.host, ep.subnet, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/view/") {
			api.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(ep.viewerURL, "https://") {
			if r.URL.Path == "/watch" {
				serveAsset(w, r, "web/index.html")
				return
			}
			if strings.HasPrefix(r.URL.Path, "/assets/") {
				webAsset(w, r)
				return
			}
		}
		http.NotFound(w, r)
	}))
}

func webAsset(w http.ResponseWriter, r *http.Request) {
	s := strings.TrimPrefix(r.URL.Path, "/assets/")
	switch s {
	case "app.js", "style.css":
		serveAsset(w, r, "web/"+s)
	default:
		http.NotFound(w, r)
	}
}

func serveAsset(w http.ResponseWriter, r *http.Request, name string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "仅支持读取页面", 405)
		return
	}
	b, e := pages.ReadFile(name)
	if e != nil {
		http.NotFound(w, r)
		return
	}
	switch {
	case strings.HasSuffix(name, ".js"):
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	case strings.HasSuffix(name, ".css"):
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
	default:
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
	}
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(b)
	}
}
