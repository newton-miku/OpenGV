// Package castpair pairs a loopback viewing page with an explicitly pasted
// LAN invitation. It forwards only viewer signaling; it has no media, owner,
// input, account or relay functionality.
package castpair

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/netip"
	"sync"
)

const (
	pairPath  = "/api/receiver/pair"
	joinPath  = "/api/view/join"
	statePath = "/api/view/state"
	stopPath  = "/api/view/stop"
	maxViews  = 8
)

// Gateway is independent of the sender. Mount both handlers only on the
// receiver loopback listener. Reuse the same instance for both handlers.
// Each pairing owns its transport, credentials and cancellation context.
type Gateway struct {
	setup        [sha256.Size]byte
	enabled      bool
	mu           sync.Mutex
	current      *pairing
	views, pairs chan struct{}
	source       func(netip.Addr) (netip.Addr, error)
	dial         func(context.Context, netip.Addr, netip.AddrPort) (net.Conn, error)
}

type pairing struct {
	ctx               context.Context
	cancel            context.CancelFunc
	peer              *http.Client
	origin            string
	invite, lease     [sha256.Size]byte
	round             string
	joining, stopping bool
}

// New expects a random, high-entropy setup token known to the local pairing
// page. An empty/malformed token leaves pairing disabled. New performs no I/O.
func New(setupToken string) *Gateway {
	return &Gateway{setup: sha256.Sum256([]byte(setupToken)), enabled: bearerChars(setupToken), views: make(chan struct{}, maxViews), pairs: make(chan struct{}, 1), source: lanSource, dial: dialLAN}
}

func (g *Gateway) PairAPI() http.Handler { return http.HandlerFunc(g.pair) }
func (g *Gateway) ViewAPI() http.Handler { return http.HandlerFunc(g.view) }

func sameDigest(a, b [sha256.Size]byte) bool { return subtle.ConstantTimeCompare(a[:], b[:]) == 1 }
func reserve(ch chan struct{}) bool {
	select {
	case ch <- struct{}{}:
		return true
	default:
		return false
	}
}

func (g *Gateway) pair(w http.ResponseWriter, r *http.Request) {
	method := ""
	if r.URL != nil && r.URL.Path == pairPath {
		method = http.MethodPost
	}
	if !route(w, r, method) {
		return
	}
	key, ok := bearer(r)
	if !ok || !g.enabled || !sameDigest(sha256.Sum256([]byte(key)), g.setup) {
		fail(w, http.StatusUnauthorized)
		return
	}
	if !reserve(g.pairs) {
		fail(w, http.StatusTooManyRequests)
		return
	}
	defer func() { <-g.pairs }()
	_, m, code := body(w, r, maxInviteBody, "inviteURL")
	if code != http.StatusOK {
		fail(w, code)
		return
	}
	dst, invite, cert, err := parseInvite(m["inviteURL"].(string))
	if err != nil {
		fail(w, http.StatusBadRequest)
		return
	}
	if _, err = g.source(dst.Addr()); err != nil {
		fail(w, http.StatusBadRequest)
		return
	}
	// Pairing does not dial the sender or join a round. Only /view/join does.
	ctx, cancel := context.WithCancel(context.Background())
	next := &pairing{ctx: ctx, cancel: cancel, peer: g.peerClient(dst, cert), origin: "https://" + dst.String(), invite: sha256.Sum256([]byte(invite))}
	g.mu.Lock()
	old := g.current
	if old != nil && sameDigest(old.invite, next.invite) {
		g.mu.Unlock()
		cancel()
		fail(w, http.StatusConflict)
		return
	}
	g.current = next
	if old != nil {
		old.cancel()
	}
	g.mu.Unlock()
	_ = json.NewEncoder(w).Encode(map[string]string{"watchURL": "/watch#invite=" + invite})
}

func (p *pairing) allowed(path string, key [sha256.Size]byte) int {
	if p == nil {
		return http.StatusGone
	}
	if path == joinPath {
		if !sameDigest(key, p.invite) {
			return http.StatusForbidden
		}
		if p.joining || p.round != "" {
			return http.StatusConflict
		}
	} else {
		if p.round == "" || !sameDigest(key, p.lease) {
			return http.StatusForbidden
		}
	}
	if p.stopping {
		return http.StatusConflict
	}
	return http.StatusOK
}

func (g *Gateway) view(w http.ResponseWriter, r *http.Request) {
	path, method := "", ""
	if r.URL != nil {
		path = r.URL.Path
	}
	switch path {
	case joinPath, stopPath:
		method = http.MethodPost
	case statePath:
		method = http.MethodGet
	}
	if !route(w, r, method) {
		return
	}
	key, ok := bearer(r)
	if !ok {
		fail(w, http.StatusUnauthorized)
		return
	}
	digest := sha256.Sum256([]byte(key))
	g.mu.Lock()
	p := g.current
	code := p.allowed(path, digest)
	g.mu.Unlock()
	if code != http.StatusOK {
		fail(w, code)
		return
	}
	if !reserve(g.views) {
		fail(w, http.StatusTooManyRequests)
		return
	}
	defer func() { <-g.views }()
	var data []byte
	var m map[string]any
	switch path {
	case joinPath:
		data, m, code = body(w, r, maxSignalBody, "name", "sdp")
	case stopPath:
		data, m, code = body(w, r, maxInviteBody, "round")
	}
	if code != http.StatusOK {
		fail(w, code)
		return
	}
	g.mu.Lock()
	if g.current != p {
		code = http.StatusConflict
	} else if code = p.allowed(path, digest); code == http.StatusOK {
		switch path {
		case joinPath:
			p.joining = true
		case stopPath:
			if m["round"] != p.round {
				code = http.StatusConflict
			} else {
				p.stopping = true
			}
		}
	}
	g.mu.Unlock()
	if code != http.StatusOK {
		fail(w, code)
		return
	}
	// Cancel on browser disconnect as well as on replacement or successful stop.
	ctx, cancel := context.WithCancel(r.Context())
	remove := context.AfterFunc(p.ctx, cancel)
	defer func() { remove(); cancel() }()
	if p.ctx.Err() != nil {
		cancel()
	}
	reply, code := p.forward(ctx, method, path, key, data)
	var encoded []byte
	if code == http.StatusOK {
		// JSON escaping may expand the upstream body. Cap local output too.
		var err error
		encoded, err = json.Marshal(reply)
		if err != nil || len(encoded) > maxSignalBody {
			code = http.StatusBadGateway
		}
	}
	g.mu.Lock()
	if g.current != p {
		code = http.StatusConflict
	} else if code == http.StatusUnauthorized || code == http.StatusForbidden || code == http.StatusGone {
		// Only an already authenticated, pinned sender can invalidate the pair here.
		// Network errors are retryable and do not invalidate a current pairing.
		g.current = nil
		p.cancel()
	} else {
		switch path {
		case joinPath:
			p.joining = false
			if code == http.StatusOK {
				p.round = reply["round"].(string)
				p.lease = sha256.Sum256([]byte(reply["lease"].(string)))
			}
		case statePath:
			if code == http.StatusOK && (p.stopping || reply["round"] != p.round) {
				code = http.StatusConflict
			}
		case stopPath:
			p.stopping = false
			if code == http.StatusOK {
				g.current = nil
				p.cancel()
			}
		}
	}
	g.mu.Unlock()
	if code != http.StatusOK {
		fail(w, code)
		return
	}
	_, _ = w.Write(encoded)
}

func (p *pairing) forward(ctx context.Context, method, path, key string, data []byte) (map[string]any, int) {
	var b io.Reader
	if data != nil {
		b = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, p.origin+path, b)
	if err != nil {
		return nil, http.StatusBadGateway
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Origin", p.origin)
	req.Header.Set("User-Agent", "")
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	resp, err := p.peer.Do(req)
	if err != nil {
		return nil, http.StatusBadGateway
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		switch resp.StatusCode {
		case 400, 401, 403, 405, 409, 410, 413, 415, 422, 429, 503:
			return nil, resp.StatusCode
		}
		return nil, http.StatusBadGateway
	}
	if !isJSON(resp.Header) || resp.ContentLength > maxSignalBody {
		return nil, http.StatusBadGateway
	}
	raw, ok := bounded(resp.Body, maxSignalBody)
	if !ok {
		return nil, http.StatusBadGateway
	}
	var m map[string]any
	switch path {
	case joinPath:
		m, ok = object(raw, "round", "lease")
		round, _ := m["round"].(string)
		lease, _ := m["lease"].(string)
		ok = ok && validRound(round) && bearerChars(lease) && lease != key
	case statePath:
		m, ok = object(raw, "round", "phase", "answer")
		round, _ := m["round"].(string)
		phase, _ := m["phase"].(string)
		answer, a := m["answer"].(string)
		_, present := m["answer"]
		ok = ok && validRound(round) && (phase == "pending" && !present || phase == "live" && a && answer != "")
	case stopPath:
		m, ok = object(raw, "ok")
		ok = ok && m["ok"] == true
	default:
		ok = false
	}
	if !ok {
		return nil, http.StatusBadGateway
	}
	return m, http.StatusOK
}

func validRound(s string) bool { return s != "" && len(s) <= 256 }
