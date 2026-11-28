package invitesignal

import (
	"bufio"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"golang.org/x/net/websocket"
)

const maxSocketInput = 1 << 20

// x/net processes RFC 6455 ping/pong frames internally before its application
// codec size limit. Bound all incoming bytes (control frames and headers too),
// preserving any pipelined bytes held by net/http's original hijack reader.
type boundedHijack struct {
	http.ResponseWriter
	h    http.Hijacker
	gate *frameGate
}
type budgetReader struct {
	r    io.Reader
	left int64
}

func (r *budgetReader) Read(p []byte) (int, error) {
	if r.left <= 0 {
		return 0, errBusy
	}
	if int64(len(p)) > r.left {
		p = p[:r.left]
	}
	n, e := r.r.Read(p)
	r.left -= int64(n)
	return n, e
}
func (w boundedHijack) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	c, rw, e := w.h.Hijack()
	if e != nil {
		return nil, nil, e
	}
	if e = c.SetDeadline(time.Now().Add(firstFrameTTL)); e != nil {
		c.Close()
		return nil, nil, e
	}
	if e = rw.Writer.Flush(); e != nil {
		c.Close()
		return nil, nil, e
	}
	w.gate.r = &budgetReader{r: rw.Reader, left: maxSocketInput}
	tc := timedConn{c}
	return tc, bufio.NewReadWriter(bufio.NewReader(w.gate), bufio.NewWriter(tc)), nil
}

func (b *Broker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var which role
	var origin string
	switch r.RequestURI {
	case "/v1/host":
		which = host
		origin = NativeOrigin
	case "/v1/viewer":
		which = viewer
		origin = b.cfg.ViewerOrigin
	default:
		http.NotFound(w, r)
		return
	}
	// No upgrades on HTTP/2, query parameters, cookies or dynamic route targets.
	if r.Method != http.MethodGet || r.ProtoMajor != 1 || r.ProtoMinor != 1 || r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	ipPort, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	source := ipPort.Addr().Unmap().String()
	if code := b.reserve(source, time.Now()); code != 0 {
		http.Error(w, "unavailable", code)
		return
	}
	defer b.release(source)
	// Validate the expected signal authority independently from the CDN origin.
	// Never trust X-Forwarded-Host, X-Forwarded-For, or Origin as host auth.
	origins := r.Header.Values("Origin")
	if r.Host != b.cfg.SignalHost || len(origins) != 1 || origins[0] != origin || len(r.Header.Values("Sec-WebSocket-Protocol")) != 0 {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	auth := r.Header.Values("Authorization")
	if which == host && b.cfg.HostKey != "" {
		if len(auth) != 1 || subtle.ConstantTimeCompare([]byte(auth[0]), []byte("Bearer "+b.cfg.HostKey)) != 1 {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
	} else if len(auth) != 0 {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	r.Header.Del("Authorization")
	r.Header.Del("Cookie")
	if !validUpgrade(r) {
		http.Error(w, "bad upgrade", http.StatusBadRequest)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "upgrade unavailable", http.StatusBadRequest)
		return
	}
	gate := &frameGate{limit: maxControlJSON}
	caps := r.Header.Values("X-OpenGV-Invite-Format")
	compact := which == host && b.cfg.CompactInvites && len(caps) == 1 && caps[0] == "2"
	websocket.Handler(func(ws *websocket.Conn) { b.serve(ws, which, source, gate, compact) }).ServeHTTP(boundedHijack{w, hj, gate}, r)
}

func validUpgrade(r *http.Request) bool {
	up := r.Header.Values("Upgrade")
	versions := r.Header.Values("Sec-WebSocket-Version")
	keys := r.Header.Values("Sec-WebSocket-Key")
	if len(up) != 1 || !strings.EqualFold(up[0], "websocket") || len(versions) != 1 || versions[0] != "13" || len(keys) != 1 || len(keys[0]) != 24 {
		return false
	}
	k, err := base64.StdEncoding.Strict().DecodeString(keys[0])
	if err != nil || len(k) != 16 {
		return false
	}
	for _, v := range r.Header.Values("Connection") {
		for _, token := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(token), "upgrade") {
				return true
			}
		}
	}
	return false
}

func (b *Broker) serve(ws *websocket.Conn, which role, source string, gate *frameGate, compact bool) {
	p := b.connect(which, source, compact)
	// Phase timers break reads/writes even when no application frames arrive.
	// Leave an independent absolute ceiling on the hijacked socket as a backstop.
	if err := ws.SetDeadline(time.Now().Add(firstFrameTTL + b.cfg.InviteTTL + b.cfg.ApprovalTTL + b.cfg.NegotiationTTL + b.cfg.ActiveTTL + sendTimeout)); err != nil {
		b.terminate(p, "closed")
		return
	}
	ws.MaxPayloadBytes = maxControlJSON
	written := make(chan struct{})
	go func() { defer close(written); b.writeLoop(ws, p) }()
	defer func() { b.terminate(p, "closed"); <-written }()
	for {
		frame, err := gate.receive(ws)
		if err != nil {
			switch {
			case errors.Is(err, websocket.ErrFrameTooLarge), errors.Is(err, errInvalid):
				b.terminate(p, "invalid")
			case errors.Is(err, errBusy):
				b.terminate(p, "busy")
			}
			return
		}
		m, err := decodeMessage(frame)
		if err != nil {
			b.terminate(p, "invalid")
			return
		}
		b.handle(p, m)
		select {
		case <-p.done:
			return
		default:
		}
		if compact && m.kind == "create" {
			continue // register2 is still a bounded control message, not SDP.
		}
		gate.limit = maxSignalJSON
		ws.MaxPayloadBytes = gate.limit // Allow a larger message only after a valid first frame.
	}
}

// Single writer per socket, separate from its reader. A blocked slow consumer
// cannot stall the registry or unrelated rooms. Terminal signals take priority
// over queued (possibly secret) messages; nothing is logged or persisted.
func (b *Broker) writeLoop(ws *websocket.Conn, p *peer) {
	defer ws.Close()
	send := func(m outbound) bool { return textCodec.Send(ws, m) == nil }
	for {
		var m outbound
		select {
		case <-p.done:
			send(outbound{Type: "end", Reason: p.reason})
			return
		case m = <-p.out:
		}
		select {
		case <-p.done:
			send(outbound{Type: "end", Reason: p.reason})
			return
		default:
		}
		if !send(m) {
			b.terminate(p, "closed")
			return
		}
	}
}
