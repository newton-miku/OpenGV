package invitesignal

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/websocket"
)

const (
	maxControlJSON = 2 << 10
	maxSDP         = 128 << 10 // Decoded UTF-8 bytes; preserve the SDP and its MAC exactly.
	maxSignalJSON  = 256 << 10 // Room for JSON escaping and envelope.
)

var (
	errInvalid = errors.New("invalid signaling message")
	errBusy    = errors.New("signaling budget exceeded")
)

// Signal only JSON text, with an explicit serialized output ceiling too.
// Disable HTML escaping: this is a WS text frame, never HTML markup.
var textCodec = websocket.Codec{Marshal: func(v any) ([]byte, byte, error) {
	m, ok := v.(outbound)
	if !ok {
		return nil, 0, errInvalid
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(m); err != nil {
		return nil, 0, errInvalid
	}
	body := bytes.TrimSuffix(buf.Bytes(), []byte{'\n'})
	if len(body) > maxSignalJSON {
		return nil, 0, errInvalid
	}
	return body, websocket.TextFrame, nil
}, Unmarshal: func(b []byte, op byte, dst any) error {
	if op != websocket.TextFrame {
		return errInvalid
	}
	*(dst.(*[]byte)) = b
	return nil
}}

type inbound struct {
	kind, room, ticket, proof, sdp, mac, reason string
}

// Use exact field names (encoding/json structs fold case), reject duplicates,
// unknown fields, non-string values, trailing objects, and wrong per-type fields.
func decodeMessage(b []byte) (inbound, error) {
	var m inbound
	if len(b) == 0 || len(b) > maxSignalJSON || !utf8.Valid(b) {
		return m, errInvalid
	}
	d := json.NewDecoder(bytes.NewReader(b))
	first, e := d.Token()
	if e != nil || first != json.Delim('{') {
		return m, errInvalid
	}
	const (
		kind = 1 << iota
		room
		ticket
		proof
		sdp
		mac
		reason
	)
	fields := 0
	for d.More() {
		k, e := d.Token()
		if e != nil {
			return m, errInvalid
		}
		v, e := d.Token()
		text, ok := v.(string)
		if e != nil || !ok {
			return m, errInvalid
		}
		var flag int
		switch k {
		case "type":
			flag = kind
			m.kind = text
		case "room":
			flag = room
			m.room = text
		case "ticket":
			flag = ticket
			m.ticket = text
		case "proof":
			flag = proof
			m.proof = text
		case "sdp":
			flag = sdp
			m.sdp = text
		case "mac":
			flag = mac
			m.mac = text
		case "reason":
			flag = reason
			m.reason = text
		default:
			return m, errInvalid
		}
		if fields&flag != 0 {
			return m, errInvalid
		}
		fields |= flag
	}
	last, e := d.Token()
	if e != nil || last != json.Delim('}') {
		return m, errInvalid
	}
	if _, e = d.Token(); e != io.EOF {
		return m, errInvalid
	}
	if m.kind != "offer" && m.kind != "answer" && len(b) > maxControlJSON {
		return m, errInvalid
	}
	switch m.kind {
	case "create", "approve", "ping":
		if fields != kind {
			return m, errInvalid
		}
	case "register2":
		if fields != kind|ticket || !canonicalToken(m.ticket, 32) {
			return m, errInvalid
		}
	case "join":
		if fields != kind|room|ticket|proof || !canonicalToken(m.room, 16) || !canonicalToken(m.ticket, 32) || !canonicalToken(m.proof, 32) {
			return m, errInvalid
		}
	case "offer", "answer":
		if fields != kind|sdp|mac || !validSDP(m.sdp) || !canonicalToken(m.mac, 32) {
			return m, errInvalid
		}
	case "end":
		if fields != kind|reason {
			return m, errInvalid
		}
		switch m.reason {
		case "closed", "denied", "expired", "invalid", "busy":
		default:
			return m, errInvalid
		}
	default:
		return m, errInvalid
	}
	return m, nil
}

// Just the bounded SDP text envelope, not a parser or a trust decision. Only
// the endpoints have K and can authenticate and interpret descriptions.
func validSDP(s string) bool {
	if len(s) > maxSDP || !(strings.HasPrefix(s, "v=0\r\n") || strings.HasPrefix(s, "v=0\n")) {
		return false
	}
	first := true
	for s != "" {
		line, rest, lf := strings.Cut(s, "\n")
		if lf {
			line = strings.TrimSuffix(line, "\r")
		}
		s = rest
		if len(line) < 2 || line[1] != '=' || !strings.ContainsRune("vosiuepcbtrzkam", rune(line[0])) || !first && line[0] == 'v' {
			return false
		}
		first = false
		for _, r := range line {
			if r < 0x20 && r != '\t' || r == 0x7f || r == utf8.RuneError {
				return false
			}
		}
	}
	return true
}

// Re-encode only contract fields. Never forward a received byte buffer.
type outbound struct {
	Type   string       `json:"type"`
	Room   string       `json:"room,omitempty"`
	Ticket string       `json:"ticket,omitempty"`
	TTL    int          `json:"ttl,omitempty"`
	Proof  string       `json:"proof,omitempty"`
	ICE    *[]iceServer `json:"iceServers,omitempty"`
	SDP    string       `json:"sdp,omitempty"`
	MAC    string       `json:"mac,omitempty"`
	Reason string       `json:"reason,omitempty"`
}
