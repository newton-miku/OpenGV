package castpair

import (
	"bytes"
	"context"
	"crypto/elliptic"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func selectPair(t *testing.T, g *Gateway, cert tls.Certificate, key string) {
	t.Helper()
	v := expectJSON(t, g.PairAPI(), http.MethodPost, pairPath, tokenFixture(1), asJSON(map[string]string{"inviteURL": inviteFixture(cert, key)}))
	if v["watchURL"] != "/watch#invite="+key {
		t.Fatal("unexpected watch fragment")
	}
}

func TestLocalRouteGuards(t *testing.T) {
	cert := certFixture(t, elliptic.P256(), nil)
	g := New(tokenFixture(1))
	g.source = func(dst netip.Addr) (netip.Addr, error) { return sourceAddress(dst, []netip.Prefix{lanFixture}) }
	g.dial = func(context.Context, netip.Addr, netip.AddrPort) (net.Conn, error) {
		t.Error("unexpected network access")
		return nil, errNetwork
	}
	key := tokenFixture(2)
	data := asJSON(map[string]string{"inviteURL": inviteFixture(cert, key)})
	for _, tc := range []struct {
		name string
		edit func(*http.Request)
		want int
	}{
		{"missingOrigin", func(r *http.Request) { r.Header.Del("Origin") }, 403},
		{"nullOrigin", func(r *http.Request) { r.Header.Set("Origin", "null") }, 403},
		{"otherOrigin", func(r *http.Request) { r.Header.Set("Origin", "http://localhost:8810") }, 403},
		{"duplicateOrigin", func(r *http.Request) { r.Header.Add("Origin", "http://"+localHostFixture) }, 403},
		{"crossSite", func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-site") }, 403},
		{"dnsRebind", func(r *http.Request) { r.Host = "evil.example:8809"; r.Header.Set("Origin", "http://"+r.Host) }, 403},
		{"lanPeer", func(r *http.Request) {
			r.RemoteAddr = "192.168.77.15:12000"
			r.Header.Set("X-Forwarded-For", "127.0.0.1")
		}, 403},
		{"badHostPort", func(r *http.Request) { r.Host = "localhost:0"; r.Header.Set("Origin", "http://"+r.Host) }, 403},
		{"noBearer", func(r *http.Request) { r.Header.Del("Authorization"); r.Header.Set("Cookie", "secret=test") }, 401},
		{"wrongBearer", func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+key) }, 401},
		{"duplicateBearer", func(r *http.Request) { r.Header.Add("Authorization", "Bearer "+key) }, 401},
		{"wrongMethod", func(r *http.Request) { r.Method = http.MethodGet }, 405},
		{"wrongPath", func(r *http.Request) { r.URL.Path = "/api/owner/invite"; r.RequestURI = r.URL.Path }, 404},
		{"query", func(r *http.Request) { r.URL.RawQuery = "url=x"; r.RequestURI += "?url=x" }, 404},
		{"escapedPath", func(r *http.Request) { r.URL.RawPath = "/api/receiver/%70air"; r.RequestURI = r.URL.RawPath }, 404},
		{"absoluteForm", func(r *http.Request) { r.URL.Scheme = "https"; r.URL.Host = "example.invalid" }, 404},
		{"wrongType", func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }, 415},
		{"badCharset", func(r *http.Request) { r.Header.Set("Content-Type", "application/json; charset=latin1") }, 415},
		{"encodedBody", func(r *http.Request) { r.Header.Set("Content-Encoding", "gzip") }, 415},
		{"sizeHeader", func(r *http.Request) { r.ContentLength = maxInviteBody + 1 }, 413},
		{"sizeStream", func(r *http.Request) {
			r.Body = io.NopCloser(strings.NewReader(strings.Repeat(" ", maxInviteBody+1)))
			r.ContentLength = -1
		}, 413},
		{"invalidUTF8", func(r *http.Request) { r.Body = io.NopCloser(bytes.NewReader([]byte{0xff})); r.ContentLength = 1 }, 400},
		{"duplicateKey", func(r *http.Request) {
			r.Body = io.NopCloser(strings.NewReader(`{"inviteURL":"a","inviteURL":"b"}`))
			r.ContentLength = -1
		}, 400},
		{"unknownKey", func(r *http.Request) {
			r.Body = io.NopCloser(strings.NewReader(`{"inviteURL":"a","target":"b"}`))
			r.ContentLength = -1
		}, 400},
		{"nestedObject", func(r *http.Request) {
			r.Body = io.NopCloser(strings.NewReader(`{"inviteURL":{}}`))
			r.ContentLength = -1
		}, 400},
		{"secondObject", func(r *http.Request) {
			r.Body = io.NopCloser(strings.NewReader(`{"inviteURL":"a"}{}`))
			r.ContentLength = -1
		}, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := localFixture(http.MethodPost, pairPath, tokenFixture(1), data)
			tc.edit(r)
			w := perform(g.PairAPI(), r)
			if w.Code != tc.want || !json.Valid(w.Body.Bytes()) || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Access-Control-Allow-Origin") != "" {
				t.Fatalf("status = %d, want %d", w.Code, tc.want)
			}
		})
	}
	if w := perform(New("").PairAPI(), localFixture(http.MethodPost, pairPath, tokenFixture(1), data)); w.Code != 401 {
		t.Fatal("empty setup token did not fail closed")
	}
	selectPair(t, g, cert, key)
	if w := perform(g.PairAPI(), localFixture(http.MethodPost, pairPath, tokenFixture(1), data)); w.Code != 409 {
		t.Fatal("duplicate live pairing reset its credentials")
	}
	for _, tc := range []struct {
		path, method, key string
		code              int
	}{
		{"/api/owner/answer", "POST", key, 404}, {"/api/view/other", "GET", key, 404}, {joinPath + "?x=1", "POST", key, 404}, {stopPath, "GET", key, 405}, {statePath, "POST", key, 405}, {joinPath, "GET", key, 405}, {statePath, "GET", key, 403}, {joinPath, "POST", tokenFixture(8), 403}, {joinPath, "POST", "", 401},
	} {
		w := perform(g.ViewAPI(), localFixture(tc.method, tc.path, tc.key, ""))
		if w.Code != tc.code {
			t.Errorf("%s %s: got %d, want %d", tc.method, tc.path, w.Code, tc.code)
		}
	}
	r := localFixture(http.MethodGet, statePath, key, "unexpected")
	if w := perform(g.ViewAPI(), r); w.Code != 400 {
		t.Fatal("GET with body accepted")
	}
	g.source = func(netip.Addr) (netip.Addr, error) { return netip.Addr{}, errNetwork }
	w := perform(g.ViewAPI(), localFixture(http.MethodPost, joinPath, key, asJSON(map[string]string{"name": "n", "sdp": "s"})))
	if w.Code != 502 {
		t.Fatal("removed subnet did not prevent dialing")
	}
}

func TestStrictProxyBoundaries(t *testing.T) {
	cert := certFixture(t, elliptic.P256(), nil)
	g := New(tokenFixture(1))
	var mode, calls atomic.Int32
	key := tokenFixture(2)
	lease := tokenFixture(3)
	upstream := serveTLS(t, cert, tls.VersionTLS13, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Host != dstFixture.String() || r.Header.Get("Origin") != "https://"+dstFixture.String() || r.RequestURI != r.URL.Path {
			t.Error("destination or Origin changed")
		}
		for _, h := range []string{"Cookie", "X-Injected", "X-Forwarded-For", "Forwarded", "Referer", "Accept-Encoding", "Sec-Fetch-Site"} {
			if r.Header.Get(h) != "" {
				t.Errorf("untrusted header %s reached upstream", h)
			}
		}
		w.Header().Set("Set-Cookie", "upstream=discard")
		w.Header().Set("X-Injected", "discard")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Content-Type", "application/json")
		switch mode.Load() {
		case 1:
			w.Header().Set("Location", "https://"+dstFixture.String()+"/redirected")
			w.WriteHeader(302)
			return
		case 2:
			w.Header().Set("Content-Type", "text/html")
			io.WriteString(w, "<html>not signaling</html>")
			return
		case 3:
			w.(http.Flusher).Flush()
			io.WriteString(w, strings.Repeat("x", maxSignalBody+1))
			return
		case 4:
			w.Header().Set("Content-Encoding", "gzip")
			io.WriteString(w, "{}")
			return
		case 5:
			io.WriteString(w, `{"round":"r","lease":"first","lease":"second"}`)
			return
		case 6:
			w.WriteHeader(409)
			io.WriteString(w, key)
			return
		case 7:
			io.WriteString(w, `{"round":"r","phase":"live","answer":"`+strings.Repeat("<", maxSignalBody/5)+`"}`)
			return
		case 8:
			w.WriteHeader(410)
			io.WriteString(w, lease)
			return
		}
		switch r.URL.Path {
		case joinPath:
			if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer "+key || !isJSON(r.Header) {
				t.Error("join request not canonical")
			}
			var v map[string]string
			if err := json.NewDecoder(r.Body).Decode(&v); err != nil || v["name"] != "n" || v["sdp"] != "s" {
				t.Error("join data changed")
			}
			json.NewEncoder(w).Encode(map[string]string{"round": "r", "lease": lease})
		case statePath:
			if r.Header.Get("Authorization") != "Bearer "+lease {
				t.Error("state bearer changed")
			}
			io.WriteString(w, `{"round":"r","phase":"pending"}`)
		default:
			t.Error("extra path reached sender")
		}
	}))
	wireFixture(t, g, upstream)
	selectPair(t, g, cert, key)
	api := g.ViewAPI()
	payload := asJSON(map[string]string{"name": "n", "sdp": "s"})
	req := func() *http.Request {
		r := localFixture(http.MethodPost, joinPath, key, payload)
		for _, h := range []string{"Cookie", "X-Injected", "X-Forwarded-For", "Forwarded", "Referer", "Accept-Encoding"} {
			r.Header.Set(h, "untrusted")
		}
		return r
	}
	// Reject oversized streaming inputs before even a TCP dial.
	r := req()
	r.ContentLength = -1
	r.Body = io.NopCloser(strings.NewReader(strings.Repeat(" ", maxSignalBody+1)))
	if w := perform(api, r); w.Code != 413 || calls.Load() != 0 {
		t.Fatal("oversized join contacted sender")
	}
	for _, tc := range []struct{ mode, code int32 }{{1, 502}, {2, 502}, {3, 502}, {4, 502}, {5, 502}, {6, 409}} {
		mode.Store(tc.mode)
		before := calls.Load()
		w := perform(api, req())
		if w.Code != int(tc.code) || calls.Load() != before+1 || strings.Contains(w.Body.String(), key) || w.Header().Get("Location") != "" || w.Header().Get("Set-Cookie") != "" {
			t.Errorf("upstream case %d: status %d; calls delta %d", tc.mode, w.Code, calls.Load()-before)
		}
	}
	mode.Store(0)
	w := perform(api, req())
	if w.Code != 200 || w.Header().Get("X-Injected") != "" || w.Header().Get("Access-Control-Allow-Origin") != "" || w.Header().Get("Set-Cookie") != "" {
		t.Fatal("successful response leaked upstream headers")
	}
	mode.Store(7)
	if w = perform(api, localFixture(http.MethodGet, statePath, lease, "")); w.Code != 502 || w.Body.Len() > maxSignalBody {
		t.Fatalf("expanded answer was not bounded: %d", w.Code)
	}
	mode.Store(0)
	expectJSON(t, api, http.MethodGet, statePath, lease, "")
	mode.Store(8)
	w = perform(api, localFixture(http.MethodGet, statePath, lease, ""))
	if w.Code != 410 || strings.Contains(w.Body.String(), lease) {
		t.Fatal("remote expiry was not sanitized")
	}
	before := calls.Load()
	w = perform(api, localFixture(http.MethodGet, statePath, lease, ""))
	if w.Code != 410 || calls.Load() != before {
		t.Fatal("expired pair contacted the sender again")
	}
}

type testTransport func(*http.Request) (*http.Response, error)

func (f testTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func setTransport(g *Gateway, f testTransport) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.current.peer.Transport = f
}
func responseFixture(r *http.Request, code int, text string) *http.Response {
	return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(text)), ContentLength: int64(len(text)), Request: r}
}

func blocker(started chan<- struct{}, release <-chan struct{}, path, lease string) testTransport {
	return func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == path {
			started <- struct{}{}
			select {
			case <-release:
			case <-time.After(5 * time.Second):
				return nil, errors.New("test barrier timed out")
			}
		}
		switch r.URL.Path {
		case joinPath:
			return responseFixture(r, 200, asJSON(map[string]string{"round": "r", "lease": lease})), nil
		case statePath:
			return responseFixture(r, 200, asJSON(map[string]string{"round": "r", "phase": "live", "answer": "stale-fixture"})), nil
		case stopPath:
			return responseFixture(r, 200, `{"ok":true}`), nil
		}
		return nil, errors.New("unexpected route")
	}
}

func awaitTest[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(4 * time.Second):
		t.Fatal("test barrier did not complete")
		var zero T
		return zero
	}
}
func asyncRequest(h http.Handler, r *http.Request) <-chan *httptest.ResponseRecorder {
	out := make(chan *httptest.ResponseRecorder, 1)
	go func() { out <- perform(h, r) }()
	return out
}

func TestOldRequestCannotChangeReplacement(t *testing.T) {
	cert := certFixture(t, elliptic.P256(), nil)
	for _, path := range []string{joinPath, statePath, stopPath} {
		t.Run(path, func(t *testing.T) {
			g := New(tokenFixture(1))
			g.source = func(dst netip.Addr) (netip.Addr, error) { return sourceAddress(dst, []netip.Prefix{lanFixture}) }
			a, b, la, lb := tokenFixture(2), tokenFixture(3), tokenFixture(4), tokenFixture(5)
			selectPair(t, g, cert, a)
			started, release := make(chan struct{}, 1), make(chan struct{})
			setTransport(g, blocker(started, release, path, la))
			api := g.ViewAPI()
			join := asJSON(map[string]string{"name": "n", "sdp": "s"})
			if path != joinPath {
				expectJSON(t, api, http.MethodPost, joinPath, a, join)
			}
			var delayed *http.Request
			switch path {
			case joinPath:
				delayed = localFixture(http.MethodPost, joinPath, a, join)
			case statePath:
				delayed = localFixture(http.MethodGet, statePath, la, "")
			case stopPath:
				delayed = localFixture(http.MethodPost, stopPath, la, asJSON(map[string]string{"round": "r"}))
			}
			old := asyncRequest(api, delayed)
			awaitTest(t, started)
			selectPair(t, g, cert, b)
			setTransport(g, blocker(nil, nil, "", lb))
			expectJSON(t, api, http.MethodPost, joinPath, b, join)
			close(release)
			w := awaitTest(t, old)
			if w.Code != 409 || strings.Contains(w.Body.String(), la) || strings.Contains(w.Body.String(), "stale-fixture") {
				t.Fatalf("old %s crossed pair boundary: %d", path, w.Code)
			}
			if w = perform(api, localFixture(http.MethodGet, statePath, la, "")); w.Code != 403 {
				t.Fatal("old lease accepted on new pair")
			}
			expectJSON(t, api, http.MethodGet, statePath, lb, "")
			expectJSON(t, api, http.MethodPost, stopPath, lb, asJSON(map[string]string{"round": "r"}))
		})
	}
}

func TestBoundedConcurrentViewsAndStop(t *testing.T) {
	cert := certFixture(t, elliptic.P256(), nil)
	g := New(tokenFixture(1))
	g.source = func(dst netip.Addr) (netip.Addr, error) { return sourceAddress(dst, []netip.Prefix{lanFixture}) }
	invite, lease := tokenFixture(2), tokenFixture(3)
	selectPair(t, g, cert, invite)
	started := make(chan struct{}, maxViews)
	release := make(chan struct{}, maxViews)
	setTransport(g, blocker(started, release, statePath, lease))
	api := g.ViewAPI()
	expectJSON(t, api, http.MethodPost, joinPath, invite, asJSON(map[string]string{"name": "n", "sdp": "s"}))
	results := make(chan *httptest.ResponseRecorder, maxViews)
	for i := 0; i < maxViews; i++ {
		go func() { results <- perform(api, localFixture(http.MethodGet, statePath, lease, "")) }()
	}
	for i := 0; i < maxViews; i++ {
		awaitTest(t, started)
	}
	if w := perform(api, localFixture(http.MethodGet, statePath, lease, "")); w.Code != 429 {
		t.Fatalf("view limit status = %d", w.Code)
	}
	release <- struct{}{}
	if w := awaitTest(t, results); w.Code != 200 {
		t.Fatal("state did not complete before stop")
	}
	if w := perform(api, localFixture(http.MethodPost, stopPath, lease, asJSON(map[string]string{"round": "other"}))); w.Code != 409 {
		t.Fatal("wrong round stopped viewer")
	}
	expectJSON(t, api, http.MethodPost, stopPath, lease, asJSON(map[string]string{"round": "r"}))
	close(release)
	for i := 1; i < maxViews; i++ {
		if w := awaitTest(t, results); w.Code != 409 || strings.Contains(w.Body.String(), "stale-fixture") {
			t.Fatal("late state survived stop")
		}
	}
	if w := perform(api, localFixture(http.MethodGet, statePath, lease, "")); w.Code != 410 {
		t.Fatal("lease survived stop")
	}
}
