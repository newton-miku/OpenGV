package invitesignal

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

type localBroker struct {
	b         *Broker
	server    *httptest.Server
	address   string
	tlsConfig *tls.Config
}

func startLocal(t *testing.T, c Config, useTLS bool) *localBroker {
	t.Helper()
	s := httptest.NewUnstartedServer(nil)
	addr := s.Listener.Addr().String()
	c.SignalHost = addr
	b, e := New(c)
	if e != nil {
		s.Listener.Close()
		t.Fatal(e)
	}
	s.Config.Handler = b
	x := &localBroker{b: b, server: s, address: addr}
	if useTLS {
		s.StartTLS()
		roots := x509.NewCertPool()
		roots.AddCert(s.Certificate())
		x.tlsConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}
	} else {
		s.Start()
	}
	t.Cleanup(func() { b.Close(); s.Close() })
	return x
}
func (x *localBroker) dial(t *testing.T, which role) *websocket.Conn {
	t.Helper()
	return x.dialFormat(t, which, "")
}
func (x *localBroker) dialFormat(t *testing.T, which role, format string) *websocket.Conn {
	t.Helper()
	scheme := "ws://"
	if x.tlsConfig != nil {
		scheme = "wss://"
	}
	path, origin := "/v1/viewer", x.b.cfg.ViewerOrigin
	if which == host {
		path, origin = "/v1/host", NativeOrigin
	}
	c, e := websocket.NewConfig(scheme+x.address+path, origin)
	if e != nil {
		t.Fatal(e)
	}
	if format != "" {
		c.Header.Set("X-OpenGV-Invite-Format", format)
	}
	c.TlsConfig = x.tlsConfig
	c.Dialer = &net.Dialer{Timeout: 2 * time.Second}
	if which == host && x.b.cfg.HostKey != "" {
		c.Header.Set("Authorization", "Bearer "+x.b.cfg.HostKey)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ws, e := c.DialContext(ctx)
	if e != nil {
		t.Fatal("local WS handshake failed")
	}
	ws.SetDeadline(time.Now().Add(5 * time.Second))
	t.Cleanup(func() { ws.Close() })
	return ws
}
func send(t *testing.T, ws *websocket.Conn, v any) {
	t.Helper()
	if err := websocket.JSON.Send(ws, v); err != nil {
		t.Fatal("could not send local fixture")
	}
}
func readKind(t *testing.T, ws *websocket.Conn, want string) outbound {
	t.Helper()
	var m outbound
	if e := websocket.JSON.Receive(ws, &m); e != nil || m.Type != want {
		t.Fatalf("wanted %s, received kind %s or read error", want, m.Type)
	}
	return m
}
func createdWS(t *testing.T, x *localBroker) (*websocket.Conn, outbound) {
	t.Helper()
	h := x.dial(t, host)
	send(t, h, map[string]string{"type": "create"})
	m := readKind(t, h, "created")
	if !canonicalToken(m.Room, 16) || !canonicalToken(m.Ticket, 32) || m.TTL != 300 || m.ICE != nil {
		t.Fatal("created invitation shape")
	}
	return h, m
}
func joinWS(t *testing.T, x *localBroker, h *websocket.Conn, m outbound) *websocket.Conn {
	t.Helper()
	v := x.dial(t, viewer)
	proof := fixtureToken(32, 3)
	send(t, v, outbound{Type: "join", Room: m.Room, Ticket: m.Ticket, Proof: proof})
	if waiting := readKind(t, v, "waiting"); waiting.ICE != nil {
		t.Fatal("ICE before approval")
	}
	if joined := readKind(t, h, "joined"); joined.Proof != proof || joined.ICE != nil {
		t.Fatal("joined proof or early ICE")
	}
	return v
}
func expectWSend(t *testing.T, ws *websocket.Conn, why string) {
	t.Helper()
	if m := readKind(t, ws, "end"); m.Reason != why || m.ICE != nil || m.SDP != "" || m.Ticket != "" {
		t.Fatal("incorrect terminal message")
	}
	var extra []byte
	if e := websocket.Message.Receive(ws, &extra); e != io.EOF {
		t.Fatal("WS not closed immediately after end")
	}
}

func TestTLSApprovedOnlyRoundTripAndClose(t *testing.T) {
	x := startLocal(t, turnConfig(), true)
	h, m := createdWS(t, x)
	v := joinWS(t, x, h, m)
	send(t, v, outbound{Type: "ping"})
	readKind(t, v, "pong")
	send(t, h, outbound{Type: "approve"})
	hi, vi := readKind(t, h, "approved"), readKind(t, v, "approved")
	if hi.ICE == nil || vi.ICE == nil || len(*hi.ICE) != 2 || len(*vi.ICE) != 2 || (*hi.ICE)[1].Username == (*vi.ICE)[1].Username {
		t.Fatal("wrong role credentials at approval")
	}
	for _, ph := range []struct {
		kind     string
		from, to *websocket.Conn
		sdp      string
	}{{"offer", v, h, "v=0\r\ns=<synthetic offer>\r\n"}, {"answer", h, v, "v=0\ns=synthetic answer\n"}} {
		mac := fixtureToken(32, 17)
		send(t, ph.from, outbound{Type: ph.kind, SDP: ph.sdp, MAC: mac})
		m := readKind(t, ph.to, ph.kind)
		if m.SDP != ph.sdp || m.MAC != mac || m.ICE != nil || m.Room != "" {
			t.Fatal("SDP transit altered")
		}
	}
	send(t, v, outbound{Type: "end", Reason: "closed"})
	expectWSend(t, v, "closed")
	expectWSend(t, h, "closed")
	x.b.Close()
	x.b.mu.Lock()
	defer x.b.mu.Unlock()
	if x.b.sockets != 0 || len(x.b.rooms) != 0 || len(x.b.peers) != 0 || x.b.sources["127.0.0.1"].rooms != 0 {
		t.Fatal("terminal path retained seats")
	}
}

// Verify the decoded SDP boundary across a real TLS socket, not just the JSON decoder.
func TestNegotiationPayloadLimitAndSourceSlotReuse(t *testing.T) {
	for _, extra := range []int{0, 1} {
		t.Run(fmt.Sprintf("extra-%d", extra), func(t *testing.T) {
			c := testConfig()
			c.SocketsPerSource = 2
			c.RoomsPerSource = 1
			x := startLocal(t, c, true)
			h, m := createdWS(t, x)
			v := joinWS(t, x, h, m)
			send(t, h, outbound{Type: "approve"})
			readKind(t, h, "approved")
			readKind(t, v, "approved")
			prefix := "v=0\r\ns="
			sdp := prefix + strings.Repeat("x", maxSDP-len(prefix)+extra)
			mac := fixtureToken(32, 11)
			send(t, v, outbound{Type: "offer", SDP: sdp, MAC: mac})
			reason := "invalid"
			if extra == 0 {
				if out := readKind(t, h, "offer"); out.SDP != sdp || out.MAC != mac {
					t.Fatal("max-size SDP changed")
				}
				reason = "closed"
				send(t, h, outbound{Type: "end", Reason: reason})
			}
			expectWSend(t, h, reason)
			expectWSend(t, v, reason)
			// Once both handlers released the source's two seats, a new invitation
			// from the same loopback must work. Do not retry requests while waiting.
			released := make(chan struct{})
			go func() { x.b.handlers.Wait(); close(released) }()
			select {
			case <-released:
			case <-time.After(time.Second):
				t.Fatal("slot release did not complete")
			}
			h2, m2 := createdWS(t, x)
			if m2.Room == m.Room || m2.Ticket == m.Ticket {
				t.Fatal("room or ticket reused")
			}
			send(t, h2, outbound{Type: "end", Reason: "closed"})
			expectWSend(t, h2, "closed")
		})
	}
}

func TestInviteExpiresOnIdleSocket(t *testing.T) {
	c := testConfig()
	c.InviteTTL = 180 * time.Millisecond
	x := startLocal(t, c, false)
	h := x.dial(t, host)
	send(t, h, outbound{Type: "create"})
	if m := readKind(t, h, "created"); m.TTL != 1 {
		t.Fatal("fractional TTL not represented as bounded seconds")
	}
	expectWSend(t, h, "expired")
	x.b.Close()
	if x.b.sockets != 0 || len(x.b.rooms) != 0 {
		t.Fatal("idle transport not reclaimed")
	}
}

func TestEndPairOnSocketLossAndDenial(t *testing.T) {
	for _, kind := range []string{"host-disconnect", "viewer-disconnect", "host-deny", "shutdown"} {
		t.Run(kind, func(t *testing.T) {
			x := startLocal(t, testConfig(), false)
			h, m := createdWS(t, x)
			v := joinWS(t, x, h, m)
			switch kind {
			case "host-disconnect":
				h.Close()
				expectWSend(t, v, "closed")
			case "viewer-disconnect":
				v.Close()
				expectWSend(t, h, "closed")
			case "host-deny":
				send(t, h, outbound{Type: "end", Reason: "denied"})
				expectWSend(t, v, "denied")
				expectWSend(t, h, "denied")
			case "shutdown":
				x.b.Close()
				expectWSend(t, h, "closed")
				expectWSend(t, v, "closed")
			}
			x.b.Close()
			if x.b.sockets != 0 || len(x.b.rooms) != 0 {
				t.Fatal("slots not released")
			}
		})
	}
}

func TestWireDeclinesEarlyOrArbitraryPayload(t *testing.T) {
	for _, kind := range []string{"offer-before-approve", "unknown-fields", "input", "binary", "nested"} {
		t.Run(kind, func(t *testing.T) {
			x := startLocal(t, testConfig(), false)
			h, m := createdWS(t, x)
			v := joinWS(t, x, h, m)
			switch kind {
			case "offer-before-approve":
				send(t, v, outbound{Type: "offer", SDP: "v=0\r\ns=test\r\n", MAC: fixtureToken(32, 1)})
			case "unknown-fields":
				send(t, v, map[string]string{"type": "ping", "extra": "fixture-only"})
			case "input":
				send(t, v, map[string]any{"type": "input-mode", "enabled": true})
			case "binary":
				if e := websocket.Message.Send(v, []byte(`{"type":"ping"}`)); e != nil {
					t.Fatal("fixture write")
				}
			case "nested":
				send(t, v, map[string]any{"type": "relay", "data": map[string]bool{"x": true}})
			}
			expectWSend(t, h, "invalid")
			expectWSend(t, v, "invalid")
		})
	}
}

func reqWithHandshake(path, authority, origin string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, path, nil)
	r.Host = authority
	r.RemoteAddr = "127.0.0.1:40123"
	r.Header.Set("Origin", origin)
	r.Header.Set("Connection", "Upgrade")
	r.Header.Set("Upgrade", "websocket")
	r.Header.Set("Sec-WebSocket-Key", base64.StdEncoding.EncodeToString(make([]byte, 16)))
	r.Header.Set("Sec-WebSocket-Version", "13")
	return r
}
func TestExactRouteOriginHostAndAuth(t *testing.T) {
	c := turnConfig()
	b, e := New(c)
	if e != nil {
		t.Fatal(e)
	}
	defer b.Close()
	httpTest := func(r *http.Request, status int) {
		t.Helper()
		w := httptest.NewRecorder()
		b.ServeHTTP(w, r)
		if w.Code != status {
			t.Errorf("expected HTTP %d got %d", status, w.Code)
		}
		if strings.Contains(w.Body.String(), c.HostKey) {
			t.Fatal("credential in diagnostic")
		}
	}
	for _, o := range []string{"", "null", NativeOrigin, c.ViewerOrigin + "/", c.ViewerOrigin + ".unrelated.invalid"} {
		httpTest(reqWithHandshake("/v1/viewer", c.SignalHost, o), 403)
	}
	for _, auth := range []string{"", "Bearer " + fixtureToken(32, 9), "Basic invalid"} {
		r := reqWithHandshake("/v1/host", c.SignalHost, NativeOrigin)
		if auth != "" {
			r.Header.Set("Authorization", auth)
		}
		httpTest(r, 403)
	}
	r := reqWithHandshake("/v1/host", c.SignalHost, c.ViewerOrigin)
	r.Header.Set("Authorization", "Bearer "+c.HostKey)
	httpTest(r, 403)
	r = reqWithHandshake("/v1/viewer", c.SignalHost, c.ViewerOrigin)
	r.Header.Set("Authorization", "Bearer "+c.HostKey)
	httpTest(r, 403)
	r = reqWithHandshake("/v1/viewer", c.SignalHost, c.ViewerOrigin)
	r.Header.Add("Origin", c.ViewerOrigin)
	httpTest(r, 403)
	r = reqWithHandshake("/v1/viewer", "wrong.test.invalid", c.ViewerOrigin)
	r.Header.Set("X-Forwarded-Host", c.SignalHost)
	httpTest(r, 403)
	r = reqWithHandshake("/v1/host", c.SignalHost, NativeOrigin)
	r.Header.Set("Authorization", "Bearer "+c.HostKey)
	r.Header.Add("Authorization", "Bearer "+c.HostKey)
	httpTest(r, 403)
	r = reqWithHandshake("/v1/viewer", c.SignalHost, c.ViewerOrigin)
	r.Header.Set("Sec-WebSocket-Protocol", "x")
	httpTest(r, 403)
	r = reqWithHandshake("/v1/viewer", c.SignalHost, c.ViewerOrigin)
	r.Header.Set("Connection", "nonupgrade")
	httpTest(r, 400)
	for _, path := range []string{"/v1/viewer?x=1", "/v1/viewer/", "/v1/other", "/v1/%68ost"} {
		httpTest(reqWithHandshake(path, c.SignalHost, c.ViewerOrigin), 404)
	}
	if b.sockets != 0 || len(b.rooms) != 0 || len(b.peers) != 0 {
		t.Fatal("denied handshakes occupied slots")
	}
}
func TestRateSourceIgnoresForwardedHeader(t *testing.T) {
	c := testConfig()
	c.UpgradesPerMinute = 1
	b, e := New(c)
	if e != nil {
		t.Fatal(e)
	}
	defer b.Close()
	for i, expect := range []int{403, 429} {
		r := reqWithHandshake("/v1/viewer", c.SignalHost, NativeOrigin)
		r.Header.Set("X-Forwarded-For", fmt.Sprintf("127.0.0.%d", 8+i))
		w := httptest.NewRecorder()
		b.ServeHTTP(w, r)
		if w.Code != expect {
			t.Error("forwarded address changed source budget")
		}
	}
}

func TestFragmentedJSONAndPipelinedFirstFrame(t *testing.T) {
	x := startLocal(t, testConfig(), false)
	urlString := "http://" + x.address + "/v1/host"
	u, _ := url.Parse(urlString)
	c, e := net.DialTimeout("tcp", x.address, 2*time.Second)
	if e != nil {
		t.Fatal("cannot open fixture socket")
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	key := base64.StdEncoding.EncodeToString(make([]byte, 16))
	hdr := fmt.Sprintf("GET /v1/host HTTP/1.1\r\nHost: %s\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: %s\r\nOrigin: %s\r\n\r\n", x.address, key, NativeOrigin)
	first := maskedFixture(1, false, `{"type":`)
	rest := maskedFixture(0, true, `"create"}`)
	if _, e = c.Write(append(append([]byte(hdr), first...), rest...)); e != nil {
		t.Fatal("cannot write fixture")
	}
	br := bufio.NewReader(c)
	resp, e := http.ReadResponse(br, &http.Request{Method: "GET", URL: u})
	if e != nil || resp.StatusCode != 101 {
		t.Fatal("no local upgrade")
	}
	if resp.Body != nil {
		defer resp.Body.Close()
	}
	o := readFixtureText(t, br)
	if o.Type != "created" || !canonicalToken(o.Room, 16) {
		t.Fatal("fragmented request not received as one message")
	}
	if _, e = c.Write(maskedFixture(1, true, `{"type":"end","reason":"closed"}`)); e != nil {
		t.Fatal("cannot end fixture")
	}
	if readFixtureText(t, br).Reason != "closed" {
		t.Fatal("unexpected end")
	}
}
func readFixtureText(t *testing.T, r *bufio.Reader) outbound {
	t.Helper()
	h, e := r.ReadByte()
	if e != nil || h != 129 {
		t.Fatal("not a complete text frame")
	}
	size, e := r.ReadByte()
	if e != nil || size >= 126 {
		t.Fatal("unexpected fixture response length")
	}
	body := make([]byte, size)
	if _, e = io.ReadFull(r, body); e != nil {
		t.Fatal("truncated fixture response")
	}
	var m outbound
	if json.Unmarshal(body, &m) != nil {
		t.Fatal("bad JSON")
	}
	return m
}
