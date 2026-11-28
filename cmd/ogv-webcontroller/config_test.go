package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

func TestCanonicalTargetAndNetwork(t *testing.T) {
	ps := []netip.Prefix{netip.MustParsePrefix("192.168.42.17/24"), netip.MustParsePrefix("10.1.2.1/31")}
	for _, s := range []string{"10.1.2.0:5", "192.168.42.1", "127.0.0.1:47000"} {
		a, e := targetAddress(s)
		if e != nil || !reachable(a.Addr(), ps) {
			t.Errorf("expected permitted local peer %s: %v", s, e)
		}
	}
	for _, s := range []string{"192.168.42.0", "192.168.42.255", "192.168.44.1", "10.1.2.2", "127.0.0.2", "[::1]:42", "::ffff:192.168.42.8", "192.168.42.8:0", "example.invalid", "192.0.2.3", "0.0.0.0:47000", "169.254.42.1", "http://192.168.42.1"} {
		a, e := targetAddress(s)
		if e == nil && reachable(a.Addr(), ps) {
			t.Errorf("unexpectedly accepted %q", s)
		}
	}
	if a, e := targetAddress("192.168.42.3"); e != nil || a.Port() != 47000 {
		t.Fatal(a, e)
	}
}
func TestLANConfigAndCanonicalOrigin(t *testing.T) {
	ps := []netip.Prefix{netip.MustParsePrefix("192.168.42.17/24"), netip.MustParsePrefix("10.9.0.6/24")}
	o := options{listen: "192.168.42.17:8443", target: "192.168.42.4", origin: "https://assist.example:8443", cert: "public.pem", key: "private.pem"}
	c, e := makeConfig(o, ps)
	if e != nil || !c.lan || c.target != "192.168.42.4:47000" {
		t.Fatal(c, e)
	}
	if !c.acceptPeer("192.168.42.9:8808") || c.acceptPeer("10.9.0.3:9000") || c.acceptPeer("127.0.0.1:1") {
		t.Fatal("peer prefix mismatch")
	}
	for _, m := range []func(*options){func(p *options) { p.target = "" }, func(p *options) { p.target = "10.77.0.4" }, func(p *options) { p.listen = "0.0.0.0:8443" }, func(p *options) { p.listen = "192.168.42.9:8443" }, func(p *options) { p.cert = "" }, func(p *options) { p.key = "" }, func(p *options) { p.origin = "http://assist.example:8443" }, func(p *options) { p.origin = "https://assist.example:8443/" }, func(p *options) { p.origin = "https://assist.example:8443?" }, func(p *options) { p.origin = "https://assist.example:8443#" }, func(p *options) { p.origin = "https://me@assist.example:8443" }, func(p *options) { p.origin = "https://assist.example:443" }, func(p *options) { p.origin = "https://192.168.42.11:8443" }, func(p *options) { p.listen = "192.168.42.17:443"; p.origin = "https://assist.example:" }, func(p *options) { p.listen = "127.0.0.1:0" }} {
		p := o
		m(&p)
		if _, e := makeConfig(p, ps); e == nil {
			t.Errorf("accepted %#v", p)
		}
	}
	cb, e := makeConfig(options{listen: "127.0.0.1:0"}, nil)
	if e != nil || cb.lan || !cb.acceptPeer("127.0.0.1:45001") || cb.acceptPeer("127.0.0.2:5151") || cb.acceptPeer("192.168.42.20:22") {
		t.Fatal("loopback boundary", e)
	}
	o.listen = "192.168.42.17:443"
	o.origin = "https://192.168.42.17"
	if _, e := makeConfig(o, ps); e != nil {
		t.Fatal(e)
	}
}
func TestHTTPRouteIsolation(t *testing.T) {
	const origin = "http://127.0.0.1:8765"
	b := newBridge(context.Background(), config{origin: origin}, strings.Repeat("k", 43), nil)
	defer b.stop()
	cases := []struct {
		m, p, host, peer, origin, site string
		want                           int
	}{
		{"GET", "/", "", "", "", "", 200}, {"GET", "/api/config", "", "", "", "", 403}, {"GET", "/api/config", "", "", "", "authorized", 200}, {"GET", "/app.js", "", "", "", "", 200}, {"GET", "/style.css", "", "", "", "", 200}, {"GET", "/app.js?q=x", "", "", "", "", 404}, {"GET", "/api/config?", "", "", "", "", 404}, {"POST", "/api/config", "", "", "", "", 405}, {"GET", "/api/config", "elsewhere.test", "", "", "", 403}, {"GET", "/api/config", "", "192.168.42.9:23", "", "", 403}, {"GET", "/api/config", "", "", "", "cross-site", 403}, {"GET", "/session", "", "", "http://other.invalid", "", 403}, {"GET", "/session", "", "", "", "", 403}, {"GET", "/files", "", "", "", "", 404}, {"GET", "/api/clipboard", "", "", "", "", 404}, {"GET", "/api/service", "", "", "", "", 404}}
	for _, q := range cases {
		r := httptest.NewRequest(q.m, origin+q.p, nil)
		r.RemoteAddr = "127.0.0.1:888"
		if q.host != "" {
			r.Host = q.host
		}
		if q.peer != "" {
			r.RemoteAddr = q.peer
		}
		if q.origin != "" {
			r.Header.Set("Origin", q.origin)
			r.Header.Set("Upgrade", "websocket")
		}
		if q.site == "authorized" {
			r.Header.Set("Authorization", "Bearer "+b.token)
		} else if q.site != "" {
			r.Header.Set("Sec-Fetch-Site", q.site)
		}
		w := httptest.NewRecorder()
		b.ServeHTTP(w, r)
		if w.Code != q.want {
			t.Errorf("%v: %d", q, w.Code)
		}
		if w.Code == http.StatusOK {
			if strings.Contains(w.Body.String(), b.token) || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
				t.Fatal("cache/token/embedding boundary", q.p)
			}
		}
	}
}
