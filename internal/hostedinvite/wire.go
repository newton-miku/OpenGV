package hostedinvite

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"strings"
	"unicode/utf8"

	"github.com/pion/stun/v4"
	"github.com/pion/webrtc/v4"
)

const (
	maxSignal  = 256 << 10
	maxSDP     = 128 << 10
	maxInput   = 2 << 10
	hostOrigin = "https://opengv-host.invalid"
)

var rawURL = base64.RawURLEncoding.Strict()

func tokenBytes(s string, n int) ([]byte, bool) {
	if len(s) != rawURL.EncodedLen(n) {
		return nil, false
	}
	b, err := rawURL.DecodeString(s)
	return b, err == nil && len(b) == n && rawURL.EncodeToString(b) == s
}

func mac(key []byte, kind, room, body string) []byte {
	h := hmac.New(sha256.New, key)
	io.WriteString(h, "opengv-web-v1\n"+kind+"\n"+room+"\n")
	io.WriteString(h, body)
	return h.Sum(nil)
}

func verify(key []byte, kind, room, body, proof string) bool {
	p, ok := tokenBytes(proof, sha256.Size)
	return ok && hmac.Equal(p, mac(key, kind, room, body))
}

// object preserves schema case and rejects duplicate names, null and trailing
// JSON. No decoding into structs with encoding/json's case-folding behavior.
type object map[string]json.RawMessage

func parseObject(b []byte, maxFields int) (object, error) {
	if !utf8.Valid(b) {
		return nil, errInvalid
	}
	d := json.NewDecoder(bytes.NewReader(b))
	t, err := d.Token()
	if err != nil || t != json.Delim('{') {
		return nil, errInvalid
	}
	m := make(object)
	for d.More() {
		k, err := d.Token()
		s, ok := k.(string)
		if err != nil || !ok || len(s) > 32 || m[s] != nil || len(m) >= maxFields {
			return nil, errInvalid
		}
		var v json.RawMessage
		if d.Decode(&v) != nil || bytes.Equal(v, []byte("null")) {
			return nil, errInvalid
		}
		m[s] = v
	}
	t, err = d.Token()
	if err != nil || t != json.Delim('}') {
		return nil, errInvalid
	}
	if _, err = d.Token(); err != io.EOF {
		return nil, errInvalid
	}
	return m, nil
}

func (m object) is(fields ...string) bool {
	if len(m) != len(fields) {
		return false
	}
	for _, k := range fields {
		if m[k] == nil {
			return false
		}
	}
	return true
}

func (m object) str(k string) string {
	var s string
	if json.Unmarshal(m[k], &s) != nil {
		return ""
	}
	return s
}

type incoming struct {
	kind, room, ticket, proof, sdp, reason string
	ttl                                    int
	servers                                []webrtc.ICEServer
}

func decodeSignal(b []byte, loop bool) (incoming, error) {
	var w incoming
	if len(b) == 0 || len(b) > maxSignal {
		return w, errInvalid
	}
	m, err := parseObject(b, 4)
	if err != nil {
		return w, err
	}
	w.kind = m.str("type")
	switch w.kind {
	case "created":
		w.room, w.ticket = m.str("room"), m.str("ticket")
		_, r := tokenBytes(w.room, 16)
		_, t := tokenBytes(w.ticket, 32)
		if !m.is("type", "room", "ticket", "ttl") || !r || !t || json.Unmarshal(m["ttl"], &w.ttl) != nil || w.ttl < 1 || w.ttl > 300 {
			return w, errInvalid
		}
	case "joined":
		w.proof = m.str("proof")
		if _, ok := tokenBytes(w.proof, 32); !ok || !m.is("type", "proof") {
			return w, errInvalid
		}
	case "approved":
		if !m.is("type", "iceServers") || len(b) > 16<<10 {
			return w, errInvalid
		}
		w.servers, err = decodeServers(m["iceServers"], loop)
		if err != nil {
			return w, err
		}
	case "offer":
		w.proof, w.sdp = m.str("mac"), m.str("sdp")
		if _, ok := tokenBytes(w.proof, 32); !ok || !m.is("type", "mac", "sdp") || len(w.sdp) == 0 || len(w.sdp) > maxSDP {
			return w, errInvalid
		}
	case "end":
		w.reason = m.str("reason")
		if !m.is("type", "reason") || endError(w.reason) == nil {
			return w, errInvalid
		}
	case "prepare2":
		w.room = m.str("room")
		if _, ok := tokenBytes(w.room, 16); !ok || !m.is("type", "room") {
			return w, errInvalid
		}
	case "pong":
		if !m.is("type") {
			return w, errInvalid
		}
	default:
		return w, errInvalid
	}
	if w.kind != "offer" && w.kind != "approved" && len(b) > 2<<10 {
		return w, errInvalid
	}
	return w, nil
}

func endError(reason string) error {
	switch reason {
	case "closed":
		return errClosed
	case "denied":
		return errDenied
	case "expired":
		return errExpired
	case "invalid":
		return errInvalid
	case "busy":
		return errBusy
	}
	return nil
}

// Only the broker's authenticated approved message can supply ICE servers.
// A plaintext loopback fixture may not cause even a STUN/TURN DNS lookup.
func decodeServers(raw []byte, loop bool) ([]webrtc.ICEServer, error) {
	var rows []json.RawMessage
	if json.Unmarshal(raw, &rows) != nil || rows == nil || len(rows) > 8 || (loop && len(rows) != 0) {
		return nil, errInvalid
	}
	var out []webrtc.ICEServer
	total := 0
	for _, row := range rows {
		m, err := parseObject(row, 3)
		if err != nil {
			return nil, err
		}
		turn := m.is("urls", "username", "credential")
		if !turn && !m.is("urls") {
			return nil, errInvalid
		}
		var s webrtc.ICEServer
		if json.Unmarshal(m["urls"], &s.URLs) != nil || len(s.URLs) == 0 {
			return nil, errInvalid
		}
		total += len(s.URLs)
		if total > 8 {
			return nil, errInvalid
		}
		if turn {
			u, c := m.str("username"), m.str("credential")
			if !printable(u, 512) || !printable(c, 512) {
				return nil, errInvalid
			}
			s.Username, s.Credential = u, c
		}
		for _, u := range s.URLs {
			if !printable(u, 512) || strings.ContainsAny(u, "@/#%\\") {
				return nil, errInvalid
			}
			p, err := stun.ParseURI(u)
			if err != nil || p.Port < 1 || p.Port > 65535 || !(validDNS(p.Host) || net.ParseIP(p.Host) != nil) {
				return nil, errInvalid
			}
			isTurn := p.Scheme == stun.SchemeTypeTURN || p.Scheme == stun.SchemeTypeTURNS
			if turn != isTurn {
				return nil, errInvalid
			}
			if _, q, has := strings.Cut(u, "?"); has && (!turn || (q != "transport=tcp" && (p.Scheme != stun.SchemeTypeTURN || q != "transport=udp"))) {
				return nil, errInvalid
			}
		}
		out = append(out, s)
	}
	return out, nil
}

func printable(s string, limit int) bool {
	if len(s) == 0 || len(s) > limit {
		return false
	}
	for i := range len(s) {
		if s[i] < 0x21 || s[i] > 0x7e {
			return false
		}
	}
	return true
}
