package invitesignal

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"golang.org/x/net/websocket"
)

func TestStrictWireFields(t *testing.T) {
	body := []string{`{"type":"create"}`, `{"type":"ping"}`, `{"type":"approve"}`, `{"type":"end","reason":"denied"}`}
	for _, s := range body {
		if _, e := decodeMessage([]byte(s)); e != nil {
			t.Error("valid control envelope rejected")
		}
	}
	bad := []string{`{}`, `[]`, `null`, `{"Type":"create"}`, `{"type":"create","type":"approve"}`, `{"type":"create"}{}`, `{"type":1}`, `{"type":"create","room":"x"}`, `{"type":"join","room":"x"}`, `{"type":"offer","sdp":"not-sdp"}`, `{"type":"pong"}`, `{"type":"input-mode","enabled":true}`, `{"type":"relay","data":{}}`, `{"type":"end","reason":"custom"}`, `{"type":"ping"}` + strings.Repeat(" ", maxControlJSON)}
	for i, s := range bad {
		if _, e := decodeMessage([]byte(s)); !errors.Is(e, errInvalid) {
			t.Errorf("accepted non-contract message #%d", i)
		}
	}
	var dst []byte
	if e := textCodec.Unmarshal([]byte(body[0]), websocket.BinaryFrame, &dst); !errors.Is(e, errInvalid) {
		t.Error("binary message accepted")
	}
}

func TestCanonicalTokensAndWholeSDPBounds(t *testing.T) {
	mac := fixtureToken(32, 7)
	room := fixtureToken(16, 0)
	for _, s := range []string{mac + "=", mac[:42], "+" + mac[1:], mac[:42] + "B"} {
		if canonicalToken(s, 32) {
			t.Error("accepted noncanonical token")
		}
	}
	b, _ := json.Marshal(map[string]string{"type": "join", "room": room, "ticket": mac, "proof": mac})
	if m, e := decodeMessage(b); e != nil || m.proof != mac {
		t.Fatal("join envelope mismatch")
	}
	for _, s := range []string{"not SDP", "v=0\r\nraw-data\n", "v=0\r\na=x\rbad", "v=0\nq=bad\n", "v=0\na=x\x01y\n", "v=0\na=\uFFFD\n"} {
		if validSDP(s) {
			t.Error("accepted malformed SDP envelope")
		}
	}
	prefix := "v=0\r\na="
	s := prefix + strings.Repeat("<", maxSDP-len(prefix))
	for _, kind := range []string{"offer", "answer"} {
		o := outbound{Type: kind, SDP: s, MAC: mac}
		b, op, e := textCodec.Marshal(o)
		if e != nil || op != websocket.TextFrame || len(b) > maxSignalJSON {
			t.Fatal("max SDP must fit a bounded text frame")
		}
		m, e := decodeMessage(b)
		if e != nil || m.sdp != s || m.mac != mac || m.kind != kind {
			t.Fatal("SDP/MAC/role changed on transit")
		}
	}
	if validSDP(s + "X") {
		t.Fatal("accepted more than 128 KiB decoded SDP")
	}
	if _, e := decodeMessage([]byte(strings.Repeat(" ", maxSignalJSON+1))); !errors.Is(e, errInvalid) {
		t.Fatal("accepted oversized frame")
	}
}
