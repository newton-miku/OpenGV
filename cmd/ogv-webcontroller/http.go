package main

import (
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"golang.org/x/net/websocket"
	"net/http"
	"net/url"
	"opengv/internal/proto"
	"opengv/internal/webnative"
	"strings"
	"sync"
	"time"
)

//go:embed web/index.html web/app.js web/style.css
var assets embed.FS

type nativeSession interface {
	Info() webnative.Info
	Pump(context.Context, func(bool, []byte) error) error
	Input(proto.InputEvent) error
	RequestKeyframe() error
	Close()
}
type dialFunc func(context.Context, string, string, func()) (nativeSession, error)

func nativeDial(ctx context.Context, target, pass string, wait func()) (nativeSession, error) {
	s, e := webnative.Dial(ctx, target, pass, wait)
	if e != nil {
		return nil, e
	}
	return s, nil
}

type bridge struct {
	ctx         context.Context
	cancel      context.CancelFunc
	cfg         config
	token, host string
	dial        dialFunc
	mu          sync.Mutex
	active      bool
	closing     bool
	last        time.Time
	upgrades    chan struct{}
	wg          sync.WaitGroup
}

func newBridge(ctx context.Context, c config, t string, d dialFunc) *bridge {
	ctx, stop := context.WithCancel(ctx)
	u, _ := url.Parse(c.origin)
	return &bridge{ctx: ctx, cancel: stop, cfg: c, token: t, host: u.Host, dial: d, upgrades: make(chan struct{}, 8)}
}
func (b *bridge) stop() { b.mu.Lock(); b.closing = true; b.cancel(); b.mu.Unlock(); b.wg.Wait() }
func (b *bridge) acquire() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closing || b.active {
		return errors.New("网关正在处理另一条会话")
	}
	n := time.Now()
	if n.Sub(b.last) < 600*time.Millisecond {
		return errors.New("请稍后再次连接")
	}
	b.last = n
	b.active = true
	return nil
}
func (b *bridge) release() { b.mu.Lock(); b.active = false; b.mu.Unlock() }
func (b *bridge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Host != b.host || !b.cfg.acceptPeer(r.RemoteAddr) {
		http.Error(w, "host or peer", http.StatusForbidden)
		return
	}
	if r.URL.RawQuery != "" || r.URL.ForceQuery || r.URL.RawPath != "" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" && r.URL.Path != "/" {
		http.Error(w, "origin", http.StatusForbidden)
		return
	}
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Permissions-Policy", "camera=(), microphone=(), display-capture=(), geolocation=(), usb=()")
	wsOrigin := "ws" + strings.TrimPrefix(b.cfg.origin, "http")
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self' "+wsOrigin+"; frame-ancestors 'none'; form-action 'none'; base-uri 'none'; object-src 'none'")
	switch r.URL.Path {
	case "/", "/app.js", "/style.css":
		f := "web/index.html"
		ct := "text/html; charset=utf-8"
		if r.URL.Path == "/app.js" {
			f = "web/app.js"
			ct = "application/javascript; charset=utf-8"
		} else if r.URL.Path == "/style.css" {
			f = "web/style.css"
			ct = "text/css; charset=utf-8"
		}
		body, e := assets.ReadFile(f)
		if e != nil {
			http.Error(w, "asset unavailable", 500)
			return
		}
		h.Set("Content-Type", ct)
		_, _ = w.Write(body)
	case "/api/config":
		if len(r.Header.Values("Authorization")) != 1 || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+b.token)) != 1 {
			http.Error(w, "startup link required", http.StatusForbidden)
			return
		}
		h.Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(struct {
			Host string `json:"host"`
		}{b.cfg.target})
	case "/session":
		if len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != b.cfg.origin || !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			http.Error(w, "origin or upgrade", http.StatusForbidden)
			return
		}
		select {
		case b.upgrades <- struct{}{}:
			defer func() { <-b.upgrades }()
		default:
			http.Error(w, "busy", 429)
			return
		}
		b.mu.Lock()
		if b.closing {
			b.mu.Unlock()
			http.Error(w, "closing", 503)
			return
		}
		b.wg.Add(1)
		b.mu.Unlock()
		defer b.wg.Done()
		server := websocket.Server{Handshake: func(c *websocket.Config, r *http.Request) error {
			if len(c.Protocol) > 0 {
				return errors.New("unsupported subprotocol")
			}
			return nil
		}, Handler: b.handleSocket}
		server.ServeHTTP(w, r)
	default:
		http.NotFound(w, r)
	}
}
