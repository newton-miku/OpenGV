package hostedinvite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"opengv/internal/proto"
	"opengv/internal/webnative"
)

const fixtureBase = "http://127.0.0.1/assist/"

var fixtureRoom = rawURL.EncodeToString(bytes.Repeat([]byte{1}, 16))
var fixtureTicket = rawURL.EncodeToString(bytes.Repeat([]byte{2}, 32))

func TestEndpointPolicy(t *testing.T) {
	for _, c := range []Config{{"https://cdn.example.org/assist/", "wss://signal.example.org/v1/host"}, {fixtureBase, "ws://127.0.0.1:3011/v1/host"}} {
		if c.Validate() != nil {
			t.Fatal("valid endpoint pair rejected")
		}
	}
	for _, c := range []Config{{"http://localhost/", "ws://127.0.0.1/v1/host"}, {fixtureBase, "ws://127.0.0.2/v1/host"}, {fixtureBase, "ws://[::1]/v1/host"}, {"https://example.org/", "ws://127.0.0.1/v1/host"}, {fixtureBase, "wss://example.org/v1/host"}, {"https://example.org/x#", "wss://example.org/v1/host"}, {"https://example.org/", "wss://wrong@example.org/v1/host"}, {"https://example.org/", "wss://example.org/v1/viewer"}, {"https://example.org/?a=b", "wss://example.org/v1/host"}, {"https://example.org/", "wss://example.org/v1/%68ost"}, {"https://example.org/", "wss://example.org:0/v1/host"}} {
		if c.Validate() == nil {
			t.Fatal("ambiguous, insecure or wrong-role endpoint allowed")
		}
	}
}

func TestHMACBoundToExactRoleRoomAndSDP(t *testing.T) {
	key := bytes.Repeat([]byte{9}, 32)
	body := "v=0\r\n"
	const known = "fP1yygV0vl3UvZ54mYzx0ciyEcMUKFaJoUj2vKRJhyA"
	if !verify(key, "offer", "synthetic-room", body, known) {
		t.Fatal("independent HMAC vector disagrees")
	}
	for _, s := range [][3]string{{"answer", "synthetic-room", body}, {"offer", "another-room", body}, {"offer", "synthetic-room", "v=0\n"}} {
		if verify(key, s[0], s[1], s[2], known) {
			t.Fatal("role/room/bytes substitution accepted")
		}
	}
	if verify(key, "offer", "synthetic-room", body, known+"=") || verify(bytes.Repeat([]byte{8}, 32), "offer", "synthetic-room", body, known) {
		t.Fatal("noncanonical or wrong-key proof accepted")
	}
}

func TestStrictWireAndBrokerICE(t *testing.T) {
	body := func(v any) []byte {
		b, e := json.Marshal(v)
		if e != nil {
			t.Fatal("fixture marshal failed")
		}
		return b
	}
	created := map[string]any{"type": "created", "room": fixtureRoom, "ticket": fixtureTicket, "ttl": 300}
	if _, e := decodeSignal(body(created), false); e != nil {
		t.Fatal("valid create rejected")
	}
	for _, ms := range []string{`{"type":"pong","type":"pong"}`, `{"Type":"pong"}`, `{"type":"pong","unexpected":true}`, `{"type":"end","reason":"arbitrary"}`, `{"type":"pong"}{}`, `{"type":"approved","iceServers":null}`, `{"type":"offer","sdp":"test","mac":null}`, `{"type":"candidate"}`} {
		if _, e := decodeSignal([]byte(ms), false); e == nil {
			t.Fatal("bad schema allowed")
		}
	}
	for _, ttl := range []any{0, 301, 1.5, "1"} {
		created["ttl"] = ttl
		if _, e := decodeSignal(body(created), false); e == nil {
			t.Fatal("bad ttl allowed")
		}
	}
	for _, v := range []string{`[]`, `[{"urls":["stun:ice.invalid:3478"]}]`, `[{"urls":["turn:ice.invalid:3478?transport=udp"],"username":"test","credential":"ephemeral"}]`} {
		if _, e := decodeServers([]byte(v), false); e != nil {
			t.Fatal("broker ICE rejected")
		}
	}
	for _, v := range []string{`null`, `[{"urls":null}]`, `[{"urls":["turn:x.invalid:3478"]}]`, `[{"urls":["stun:x.invalid:3478"],"username":"x","credential":"y"}]`, `[{"urls":["http://x.invalid:80"]}]`, `[{"urls":["stun:x.invalid:3478"],"extra":"x"}]`} {
		if _, e := decodeServers([]byte(v), false); e == nil {
			t.Fatal("unexpected ICE shape accepted")
		}
	}
	if _, e := decodeServers([]byte(`[{"urls":["stun:127.0.0.1:3478"]}]`), true); e == nil {
		t.Fatal("plaintext fixture attempted external ICE configuration")
	}
}

const keyDown = `{"type":"input","kind":"key","code":"KeyA","down":true}`
const keyUp = `{"type":"input","kind":"key","code":"KeyA","down":false}`
const enable = `{"type":"input-mode","enabled":true}`
const disable = `{"type":"input-mode","enabled":false}`
const buttonDown = `{"type":"input","kind":"button","button":"left","down":true,"x":7,"y":8}`

func TestInputRequiresFreshOptInAfterIDRAndResetsReverse(t *testing.T) {
	var got []proto.InputEvent
	g := inputGate{ctx: context.Background(), send: func(e proto.InputEvent) error { got = append(got, e); return nil }}
	send := func(s string) {
		t.Helper()
		if g.message(true, []byte(s)) != nil {
			t.Fatal("valid event rejected")
		}
	}
	send(keyDown)
	send(enable)
	send(keyDown)
	g.idrWritten()
	send(keyDown)
	if len(got) != 0 {
		t.Fatal("premature enable was latched")
	}
	send(enable)
	send(keyDown)
	send(keyDown)
	send(buttonDown)
	send(disable)
	send(keyDown)
	if len(got) != 5 || got[0].Type != proto.InKey || got[0].P3 != 1 || got[1].Type != proto.InMouseAbs || got[2].P2 != 1 || got[3].Type != proto.InMouseBtn || got[3].P2 != 0 || got[4].P3 != 0 {
		t.Fatal("events not balanced or reversed")
	}
	send(enable)
	send(keyDown)
	g.stop()
	g.stop()
	if len(got) != 7 || got[6].P3 != 0 || g.message(true, []byte(keyDown)) == nil {
		t.Fatal("terminal gate did not reset and seal")
	}
}

func TestInvalidChannelPayloadSealsBeforeNextEvent(t *testing.T) {
	cases := []struct {
		text bool
		data string
	}{{false, keyDown}, {true, `{"type":"input-mode","enabled":null}`}, {true, `{"type":"input-mode","enabled":true,"enabled":false}`}, {true, `{"type":"input-mode","Enabled":true}`}, {true, `{"type":"input","kind":"clipboard"}`}, {true, `{"type":"input","kind":"move","x":7,"y":70000}`}, {true, `{"type":"input","kind":"key","code":"UnknownKey","down":true}`}, {true, strings.Repeat(" ", maxInput+1)}}
	for _, tc := range cases {
		var got []proto.InputEvent
		g := inputGate{ctx: context.Background(), send: func(e proto.InputEvent) error { got = append(got, e); return nil }}
		g.idrWritten()
		_ = g.message(true, []byte(enable))
		_ = g.message(true, []byte(keyDown))
		if g.message(tc.text, []byte(tc.data)) != errInvalid || g.message(true, []byte(keyDown)) != errClosed || len(got) != 2 || got[1].P3 != 0 {
			t.Fatal("invalid input did not seal and release immediately")
		}
	}
	g := inputGate{ctx: context.Background(), send: func(proto.InputEvent) error { return errors.New("synthetic write failure") }}
	g.idrWritten()
	_ = g.message(true, []byte(enable))
	if g.message(true, []byte(keyDown)) != errMedia || !g.sealed {
		t.Fatal("failed native write did not seal")
	}
}

// Built from redacted structural facts only. No captured browser SDP, ICE
// credential, candidate address or real DTLS certificate is reused here.
func chromeShape() string {
	lines := []string{"v=0", "o=- 1 1 IN IP4 127.0.0.1", "s=-", "t=0 0", "a=group:BUNDLE 0 1", "a=extmap-allow-mixed", "a=msid-semantic: WMS", "m=video 9 UDP/TLS/RTP/SAVPF 96 97 98 99 100", "c=IN IP4 0.0.0.0", "a=mid:0", "a=rtcp:9 IN IP4 0.0.0.0", "a=recvonly", "a=rtcp-mux", "a=rtcp-rsize", "a=rtcp-xr:rcvr-rtt=all", "a=candidate:1 1 udp 1234 127.0.0.1 12345 typ host"}
	for i, p := range []string{"42001f", "42e01f", "4d001f", "f4001f", "64001f"} {
		pt := []string{"96", "97", "98", "99", "100"}[i]
		lines = append(lines, "a=rtpmap:"+pt+" H264/90000", "a=rtcp-fb:"+pt+" nack pli", "a=fmtp:"+pt+" level-asymmetry-allowed=1;packetization-mode=1;profile-level-id="+p)
	}
	lines = append(lines, "m=application 9 UDP/DTLS/SCTP webrtc-datachannel", "c=IN IP4 0.0.0.0", "a=mid:1", "a=sctp-port:5000", "a=max-message-size:262144")
	return strings.Join(lines, "\r\n") + "\r\n"
}

func TestChrome158ReceiveOnlyVideoShape(t *testing.T) {
	raw := chromeShape()
	info := webnative.Info{Width: 128, Height: 96, FPS: 10}
	for _, tc := range []struct {
		src streamProfile
		pt  byte
	}{{streamProfile{0x42, 0xc0, 0x1e}, 97}, {streamProfile{0x4d, 0, 0x1f}, 98}, {streamProfile{0x64, 0, 0x1f}, 100}} {
		got, e := parseOffer(raw, tc.src, info)
		if e != nil || byte(got.PayloadType) != tc.pt {
			t.Fatal("compatible native profile was rejected or mislabeled")
		}
	}
	p := streamProfile{0x42, 0xc0, 0x1e}
	for _, mod := range [][2]string{{"rcvr-rtt=all", "rcvr-rtt=all other"}, {"rcvr-rtt=all", "https://fixture.invalid/"}, {"rcvr-rtt=all", "rcvr-rtt=all\r\na=rtcp-xr:rcvr-rtt=all"}, {"a=sctp-port:5000", "a=rtcp-xr:rcvr-rtt=all\r\na=sctp-port:5000"}, {"a=group:BUNDLE 0 1", "a=rtcp-xr:rcvr-rtt=all\r\na=group:BUNDLE 0 1"}, {"a=recvonly", "a=sendrecv"}, {"a=recvonly", "a=recvonly\r\na=ssrc:1 cname:x"}, {"m=application 9", "m=application 0"}, {"a=mid:1", "a=mid:0"}, {"a=rtcp-mux\r\n", ""}, {"a=sctp-port:5000", "a=sctp-port:5000\r\na=dcmap:0 label=x"}, {"m=application 9", "m=audio 9 UDP/TLS/RTP/SAVPF 96\r\nm=application 9"}, {"transport=udp", ""}} {
		if !strings.Contains(raw, mod[0]) {
			continue
		}
		if _, e := parseOffer(strings.ReplaceAll(raw, mod[0], mod[1]), p, info); e == nil {
			t.Fatal("unexpected scope, capability or extension accepted")
		}
	}
	for _, src := range []streamProfile{{0x42, 0xc0, 0x29}, {0x64, 0x0c, 0x1f}, {0xf4, 0, 0x1f}} {
		if _, e := parseOffer(raw, src, info); e == nil {
			t.Fatal("decoder level/profile mismatch accepted")
		}
	}
	for _, name := range []string{"max-fs=8", "max-mbps=8"} {
		if _, e := parseOffer(strings.ReplaceAll(raw, "42e01f", "42e01f;"+name), p, info); e == nil {
			t.Fatal("explicit receiver dimension limit ignored")
		}
	}
	// Probing an IDR must not mutate the original elementary stream.
	au := append([]byte(nil), sampleIDR...)
	if q, ok := keyProfile(au); !ok || q != p || !slices.Equal(au, sampleIDR) {
		t.Fatal("native SPS profile not recognized read-only")
	}
	for _, x := range [][]byte{{0, 0, 1, 0x65, 1}, sampleIDR[:7], {0, 0, 1, 0x67, 0xf4, 0, 0x1f, 0, 0, 1, 0x68, 1, 0, 0, 1, 0x65, 1}} {
		if _, ok := keyProfile(x); ok {
			t.Fatal("unsupported or unconfigured stream admitted")
		}
	}
}

func TestSocketUpgradeDoesNotRedirectOrTrustTestCertificate(t *testing.T) {
	var redirected, first atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { redirected.Add(1) }))
	defer remote.Close()
	key := rawURL.EncodeToString(bytes.Repeat([]byte{4}, 32))
	t.Setenv("OGV_INVITE_HOST_KEY", key)
	entry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer "+key && r.Header.Get("Origin") == hostOrigin {
			first.Add(1)
		}
		http.Redirect(w, r, remote.URL+"/v1/host", http.StatusFound)
	}))
	defer entry.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	acquire := func(context.Context, func()) (Media, error) { t.Fatal("unauthorized acquire"); return nil, nil }
	update := func(e Event) {
		if e.URL != "" {
			t.Fatal("secrets in failed upgrade event")
		}
	}
	if e := Run(ctx, Config{fixtureBase, "ws" + strings.TrimPrefix(entry.URL, "http") + "/v1/host"}, acquire, update); e != errSignal || first.Load() != 1 || redirected.Load() != 0 {
		t.Fatal("one-hop credential boundary failed")
	}
	srv := httptest.NewUnstartedServer(http.NotFoundHandler())
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	defer srv.Close()
	if e := Run(ctx, Config{"https://127.0.0.1/", "wss" + strings.TrimPrefix(srv.URL, "https") + "/v1/host"}, acquire, update); e != errSignal {
		t.Fatal("untrusted TLS certificate accepted")
	}
	t.Setenv("OGV_INVITE_HOST_KEY", "bad")
	if e := Run(ctx, Config{fixtureBase, "ws" + strings.TrimPrefix(entry.URL, "http") + "/v1/host"}, acquire, update); e != errConfig || first.Load() != 1 {
		t.Fatal("invalid local bearer attempted handshake")
	}
}
