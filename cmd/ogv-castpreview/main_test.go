package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"opengv/internal/castpair"
)

func TestOriginAndOptions(t *testing.T) {
	for _, v := range []struct {
		in   string
		port int
		out  string
		n    int
	}{{"https://Cast.Example.COM:443/", 0, "https://cast.example.com", 443}, {"https://mirror.local:8443", 8443, "https://mirror.local:8443", 8443}, {"https://192.168.21.3:9443", 0, "https://192.168.21.3:9443", 9443}} {
		u, n, e := parseOrigin(v.in, v.port)
		if e != nil || n != v.n || u.String() != v.out {
			t.Fatalf("origin %q: %v %d", v.in, e, n)
		}
	}
	for _, v := range []string{"http://test.local", "https://127.0.0.1", "https://8.8.8.8:8443", "https://t.local/watch", "https://t.local:8443?", "https://x@y.test", "https://t.local#", "https://t.local:", "https://_.local", "https://t.local:70000"} {
		if _, _, e := parseOrigin(v, 0); e == nil {
			t.Fatalf("expected invalid: %s", v)
		}
	}
	for _, o := range []options{{selfTest: true, port: 8443}, {port: 65536}, {ip: "0.0.0.0"}, {origin: "https://cast.local"}, {cert: "c", key: "k"}, {origin: "https://cast.local:8443", cert: "c", key: "k", port: 8000}} {
		if o.validate() == nil {
			t.Errorf("accepted conflicting launch options: %+v", o)
		}
	}
}

func TestNICPriorityAndPinnedProfile(t *testing.T) {
	devs := []nic{{name: "vEthernet WSL", ip: net.IPv4(172, 23, 1, 2)}, {name: "Wi-Fi", ip: net.IPv4(192, 168, 20, 8)}}
	for _, v := range []struct{ want, got string }{{"", "Wi-Fi"}, {"172.23.1.2", "vEthernet WSL"}} {
		d, e := selectNIC(devs, v.want)
		if e != nil || d.name != v.got {
			t.Fatal(d.name, e)
		}
	}
	if _, e := selectNIC(devs, "192.168.11.88"); e == nil {
		t.Fatal("unexpected unassigned IP")
	}
	if _, e := selectNIC(nil, ""); e == nil {
		t.Fatal("missing private NIC accepted")
	}
	now := time.Now()
	ip := net.IPv4(192, 168, 20, 8)
	c, err := temporaryLeaf(ip, now)
	if err != nil {
		t.Fatal(err)
	}
	l := c.Leaf
	k, ok := l.PublicKey.(*ecdsa.PublicKey)
	if l.IsCA || !ok || k.Curve != elliptic.P256() || len(c.Certificate) != 1 || !l.NotAfter.After(now.Add(23*time.Hour)) || l.NotAfter.After(now.Add(25*time.Hour)) {
		t.Fatal("unexpected temporary profile")
	}
	pool := x509.NewCertPool()
	pool.AddCert(l)
	if _, err = l.Verify(x509.VerifyOptions{Roots: pool, DNSName: ip.String(), CurrentTime: now}); err != nil {
		t.Fatal(err)
	}
	if l.VerifyHostname("192.168.20.9") == nil {
		t.Fatal("unexpected other address")
	}
	a, _ := newSecret()
	b, _ := newSecret()
	buf, err := base64.RawURLEncoding.DecodeString(a)
	if err != nil || len(buf) != 32 || a == b {
		t.Fatal("random capabilities are not distinct 256-bit tokens")
	}
}

func request(h http.Handler, method, host, path, remote, body, token, origin string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://"+host+path, strings.NewReader(body))
	r.RemoteAddr = remote
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestLauncherExplicitStartAndSelfTest(t *testing.T) {
	const host = "127.0.0.1:9150"
	const peer = "127.0.0.1:44211"
	var calls atomic.Int32
	l := &launcher{opt: options{selfTest: true}, setup: "setup-test", owner: "owner-test", localHost: host, gateway: castpair.New("setup-test"), quit: func() { calls.Add(1) }, open: func(options) (endpoint, error) { panic("must not open a LAN listener in loopback tests") }}
	h := filtered(host, nil, http.HandlerFunc(l.local))
	req := func(m, p, body, token, origin string) *httptest.ResponseRecorder {
		return request(h, m, host, p, peer, body, token, origin)
	}
	home := req("GET", "/", "", "", "")
	if home.Code != 200 || strings.Contains(home.Body.String(), l.owner) || strings.Contains(home.Body.String(), l.setup) || l.active() != nil {
		t.Fatal("loading the homepage must reveal no capabilities or start sharing")
	}
	for _, v := range []struct {
		p, body, token, origin string
		code                   int
	}{{"/api/setup/share", "{}", "", "http://" + host, 403}, {"/api/setup/share", "{}", l.setup, "https://example.test", 403}, {"/api/setup/share", "null", l.setup, "http://" + host, 400}, {"/api/setup/share", "{}", l.setup, "", 403}} {
		if w := req("POST", v.p, v.body, v.token, v.origin); w.Code != v.code || l.active() != nil {
			t.Fatalf("setup guard %d, expected %d", w.Code, v.code)
		}
	}
	w := req("POST", "/api/setup/share", "{}", l.setup, "http://"+host)
	var ans map[string]string
	if e := json.Unmarshal(w.Body.Bytes(), &ans); e != nil || w.Code != 200 || ans["shareURL"] != "/share#owner="+l.owner || l.outside != nil {
		t.Fatal("self-test share startup")
	}
	before := l.active()
	if e := l.startShare(); e != nil || l.active() != before {
		t.Fatal("idempotent start")
	}
	if v := req("POST", "/api/owner/invite", "{}", l.owner, "http://"+host); v.Code != 200 {
		t.Errorf("owner invite status %d", v.Code)
	}
	if v := req("GET", "/api/view/state", "", l.owner, ""); v.Code == 200 {
		t.Fatal("owner cannot act as viewer")
	}
	if w := req("POST", "/api/setup/quit", "{}", l.setup, "http://"+host); w.Code != 200 || calls.Load() != 1 {
		t.Fatal("quit is a protected explicit action")
	}
}

func TestPageOriginsRolesAndHeaders(t *testing.T) {
	const owner = "127.0.0.1:9921"
	const watched = "mirror.example:8443"
	const remote = "192.168.40.4:9019"
	_, sub, _ := net.ParseCIDR("192.168.40.0/24")
	dummy := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	https := viewerSite(endpoint{host: watched, viewerURL: "https://mirror.example:8443/watch", subnet: sub}, dummy)
	auto := viewerSite(endpoint{host: watched, viewerURL: "ogvcast://192.168.40.2:8443/watch?cert=public", subnet: sub}, dummy)
	for _, v := range []struct {
		h                http.Handler
		host, path, from string
		code             int
	}{{https, watched, "/watch", remote, 200}, {https, watched, "/assets/app.js", remote, 200}, {https, watched, "/assets/start.js", remote, 404}, {https, watched, "/share", remote, 404}, {https, watched, "/api/setup/share", remote, 404}, {https, watched, "/api/owner/state", remote, 404}, {https, watched, "/api/view/state", remote, 204}, {auto, watched, "/watch", remote, 404}, {auto, watched, "/api/view/state", remote, 204}, {https, "other.example:8443", "/watch", remote, 403}, {https, watched, "/watch", "192.168.41.4:9931", 403}, {https, watched, "/watch?foo=x", remote, 404}, {filtered(owner, nil, dummy), owner, "/share", remote, 403}, {filtered(owner, nil, dummy), "other.example:9921", "/share", "127.0.0.1:3", 403}} {
		w := request(v.h, "GET", v.host, v.path, v.from, "", "", "")
		if w.Code != v.code {
			t.Errorf("route %s: status %d want %d", v.path, w.Code, v.code)
		}
	}
	v := request(https, "GET", watched, "/watch", remote, "", "", "")
	if !strings.Contains(v.Header().Get("Permissions-Policy"), "display-capture=()") || v.Header().Get("Cache-Control") != "no-store" || v.Header().Get("X-Frame-Options") != "DENY" || v.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("unexpected watching permissions")
	}
	v = request(filtered(owner, nil, dummy), "GET", owner, "/share", "127.0.0.1:3", "", "", "")
	if !strings.Contains(v.Header().Get("Permissions-Policy"), "display-capture=(self)") {
		t.Fatal("local share must allow the browser picker")
	}
}

func TestConcurrentStartUsesOneListener(t *testing.T) {
	var starts atomic.Int32
	l := &launcher{owner: "t", quit: func() {}, open: func(options) (endpoint, error) {
		starts.Add(1)
		n, e := net.Listen("tcp4", "127.0.0.1:0")
		if e != nil {
			return endpoint{}, e
		}
		return endpoint{listener: n, host: n.Addr().String(), viewerURL: "ogvcast://test/watch"}, nil
	}}
	var group sync.WaitGroup
	for i := 0; i < 8; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			if e := l.startShare(); e != nil {
				t.Error(e)
			}
		}()
	}
	group.Wait()
	l.close(t.Context())
	if starts.Load() != 1 {
		t.Fatal("multiple LAN listeners")
	}
	if l.startShare() == nil {
		t.Fatal("restarted after quit")
	}
}
