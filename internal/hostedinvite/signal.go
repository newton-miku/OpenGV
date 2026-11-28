package hostedinvite

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/websocket"

	"opengv/internal/proto"
)

const (
	signalDialTime  = 10 * time.Second
	signalWriteTime = 3 * time.Second
	signalPing      = 20 * time.Second
	signalSilence   = 50 * time.Second
)

// x/net's default Message codec accepts binary frames as strings. Our broker
// protocol is text-only (and never ferries RTP or control inputs).
var textFrame = websocket.Codec{Unmarshal: func(data []byte, typ byte, dest any) error {
	if typ != websocket.TextFrame {
		return errInvalid
	}
	*(dest.(*[]byte)) = data
	return nil
}}

type signalConn struct {
	ws       *websocket.Conn
	loop     bool
	mu       sync.Mutex // incoming protocol phase and outstanding app ping
	expect   string
	pingSent bool
	writes   sync.Mutex
	wg       sync.WaitGroup
	in       chan incoming
	cancel   context.CancelCauseFunc
}

// DialContext performs a single direct WebSocket upgrade, never follows
// redirections and only accepts the normal verified TLS certificate chain.
func dialSignal(ctx context.Context, c Config, cancel context.CancelCauseFunc) (*signalConn, error) {
	cfg, err := websocket.NewConfig(c.HostSignal, hostOrigin)
	if err != nil {
		return nil, errConfig
	}
	cfg.Header.Set("X-OpenGV-Invite-Format", "2")
	loop := cfg.Location.Scheme == "ws"
	if key := os.Getenv("OGV_INVITE_HOST_KEY"); key != "" {
		if _, ok := tokenBytes(key, 32); !ok {
			return nil, errConfig
		}
		cfg.Header.Set("Authorization", "Bearer "+key)
	}
	if !loop {
		cfg.TlsConfig = &tls.Config{MinVersion: tls.VersionTLS12, ServerName: cfg.Location.Hostname()}
	}
	cfg.Dialer = &net.Dialer{Timeout: signalDialTime}
	dialCtx, done := context.WithTimeout(ctx, signalDialTime)
	defer done()
	ws, err := cfg.DialContext(dialCtx)
	if err != nil {
		return nil, errSignal
	}
	ws.MaxPayloadBytes = maxSignal
	s := &signalConn{ws: ws, loop: loop, in: make(chan incoming, 4), cancel: cancel}
	s.wg.Add(2)
	go s.receive(ctx)
	go s.heartbeat(ctx)
	return s, nil
}

func (s *signalConn) send(msg any) error {
	b, err := json.Marshal(msg)
	if err != nil || len(b) > maxSignal {
		return errInvalid
	}
	s.writes.Lock()
	defer s.writes.Unlock()
	if s.ws.SetWriteDeadline(time.Now().Add(signalWriteTime)) != nil || websocket.Message.Send(s.ws, string(b)) != nil {
		return errSignal
	}
	return nil
}

// Capable native hosts still send a v1 create first. Old brokers ignore the
// non-secret capability header and reply created, with no failed attempt/retry.
const createReply = "create response" // Internal expectation, never a wire type.

func matchesReply(expect, kind string) bool {
	if expect == createReply {
		return kind == "created" || kind == "prepare2"
	}
	return kind == expect
}

func (s *signalConn) invite(ctx context.Context) (fragment string, parts proto.InviteParts, ttl int, err error) {
	until := time.Now().Add(signalDialTime)
	if err = s.request("create", createReply); err != nil {
		return
	}
	reply, err := s.next(ctx, createReply, until)
	if err != nil {
		return
	}
	if reply.kind == "prepare2" {
		fragment, parts, err = proto.NewCompactInvite(reply.room)
		if err != nil {
			return "", proto.InviteParts{}, 0, errConfig
		}
		// Explicit allowlist: never marshal parts, the share fragment, or the seed.
		if err = s.requestMessage(map[string]string{"type": "register2", "ticket": parts.Ticket}, "created"); err == nil {
			reply, err = s.next(ctx, "created", until)
		}
		if err == nil && (reply.room != parts.Room || reply.ticket != parts.Ticket) {
			err = errInvalid
		}
		if err != nil {
			clear(parts.Key[:])
			return "", proto.InviteParts{}, 0, err
		}
	} else {
		parts.Room, parts.Ticket = reply.room, reply.ticket
		if _, err = rand.Read(parts.Key[:]); err != nil {
			return "", proto.InviteParts{}, 0, errConfig
		}
		fragment = parts.LegacyFragment()
	}
	return fragment, parts, reply.ttl, nil
}

func (s *signalConn) request(kind, expect string) error {
	return s.requestMessage(map[string]string{"type": kind}, expect)
}

func (s *signalConn) requestMessage(msg map[string]string, expect string) error {
	s.mu.Lock()
	if s.expect != "" {
		s.mu.Unlock()
		return errInvalid
	}
	s.expect = expect
	s.mu.Unlock()
	return s.send(msg)
}

func (s *signalConn) receive(ctx context.Context) {
	defer s.wg.Done()
	for ctx.Err() == nil {
		var b []byte
		if s.ws.SetReadDeadline(time.Now().Add(signalSilence)) != nil {
			s.cancel(errSignal)
			return
		}
		if err := textFrame.Receive(s.ws, &b); err != nil {
			if errors.Is(err, errInvalid) || errors.Is(err, websocket.ErrFrameTooLarge) {
				s.cancel(errInvalid)
			} else {
				s.cancel(errSignal)
			}
			return
		}
		w, err := decodeSignal(b, s.loop)
		if err != nil {
			s.cancel(errInvalid)
			return
		}
		if w.kind == "end" {
			s.cancel(endError(w.reason))
			return
		}
		s.mu.Lock()
		if w.kind == "pong" && s.pingSent {
			s.pingSent = false
			s.mu.Unlock()
			continue
		}
		if !matchesReply(s.expect, w.kind) {
			s.mu.Unlock()
			s.cancel(errInvalid)
			return
		}
		switch w.kind {
		case "created":
			s.expect = "joined"
		case "approved":
			s.expect = "offer"
		default:
			s.expect = ""
		}
		s.mu.Unlock()
		select {
		case s.in <- w:
		default:
			s.cancel(errInvalid)
			return
		}
	}
}

func (s *signalConn) heartbeat(ctx context.Context) {
	defer s.wg.Done()
	t := time.NewTicker(signalPing)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.mu.Lock()
			missed := s.pingSent
			s.pingSent = true
			s.mu.Unlock()
			if missed || s.send(map[string]string{"type": "ping"}) != nil {
				s.cancel(errSignal)
				return
			}
		}
	}
}

// Cancel the heartbeat before close. A read deadline also interrupts a reader
// still blocked when the local owner cancels. Join both workers before returning.
func (s *signalConn) close(reason string) {
	if endError(reason) == nil {
		reason = "closed"
	}
	_ = s.send(map[string]string{"type": "end", "reason": reason})
	_ = s.ws.SetDeadline(time.Now())
	_ = s.ws.Close()
	s.wg.Wait()
}

func (s *signalConn) next(ctx context.Context, kind string, until time.Time) (incoming, error) {
	t := time.NewTimer(time.Until(until))
	defer t.Stop()
	select {
	case <-t.C:
		return incoming{}, errExpired
	case <-ctx.Done():
		return incoming{}, context.Cause(ctx)
	case m := <-s.in:
		if ctx.Err() != nil {
			return incoming{}, context.Cause(ctx)
		}
		if !matchesReply(kind, m.kind) {
			return incoming{}, errInvalid
		}
		return m, nil
	}
}

func signalReason(err error) string {
	switch err {
	case errExpired:
		return "expired"
	case errInvalid:
		return "invalid"
	case errDenied:
		return "denied"
	case errBusy:
		return "busy"
	}
	return "closed"
}

func eventReason(err error) string {
	switch err {
	case errConfig:
		return "config"
	case errSignal:
		return "signal"
	case errMedia:
		return "media"
	case errRTC:
		return "rtc"
	}
	return signalReason(err)
}

func loopConfig(c Config) bool { return strings.HasPrefix(c.HostSignal, "ws://") }
