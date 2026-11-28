package invitesignal

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"
)

func testConfig() Config {
	c := Defaults()
	c.ViewerOrigin = "https://viewer.test.invalid"
	c.SignalHost = "signal.test.invalid"
	return c
}
func fixtureToken(n int, fill byte) string {
	return base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{fill}, n))
}
func turnConfig() Config {
	c := testConfig()
	c.HostKey = fixtureToken(32, 1)
	c.TURNSecret = bytes.Repeat([]byte{'X'}, 48)
	c.STUNURLs = []string{"stun:127.0.0.1:3478"}
	c.TURNURLs = []string{"turns:127.0.0.1:5349?transport=tcp"}
	return c
}

func TestOriginsAndAuthorities(t *testing.T) {
	for _, s := range []string{"https://cdn.test.invalid", "https://cdn.test.invalid:4443", "http://127.0.0.1:8888", "https://[::1]:4443"} {
		if !viewerOrigin(s) {
			t.Error("rejected exact origin")
		}
	}
	for _, s := range []string{"", "null", NativeOrigin, NativeOrigin + ":443", "https://OPENGV-HOST.invalid", "http://127.0.0.2", "http://localhost", "http://cdn.test.invalid", "https://cdn.test.invalid/", "https://user@cdn.test.invalid", "https://*.test.invalid", "https://cdn.test.invalid:0", "https://cdn.test.invalid:0012", "https://cdn.test.invalid#x", "https://cdn.test.invalid?x"} {
		if viewerOrigin(s) {
			t.Error("accepted invalid or native-reserved viewer origin")
		}
	}
	for _, s := range []string{"signal.test.invalid:443", "127.0.0.1:18080", "[::1]:443"} {
		if !authority(s) {
			t.Error("invalid host policy")
		}
	}
	for _, s := range []string{"", "user@signal.invalid", "signal.invalid:", "signal.invalid:99999", "[invalid]", "signal.invalid/path", "[fe80::1%25lo0]"} {
		if authority(s) {
			t.Error("accepted invalid authority")
		}
	}
}

func TestConfigHardBounds(t *testing.T) {
	base := testConfig()
	if base.Validate() != nil {
		t.Fatal("invalid defaults")
	}
	for i, m := range []func(*Config){
		func(c *Config) { c.InviteTTL = 301 * time.Second }, func(c *Config) { c.ApprovalTTL = 91 * time.Second }, func(c *Config) { c.NegotiationTTL = 3*time.Minute + 1 }, func(c *Config) { c.ActiveTTL = 2*time.Hour + 1 }, func(c *Config) { c.InviteTTL = 0 },
		func(c *Config) { c.MaxRooms = 4097 }, func(c *Config) { c.RoomsPerSource = 0 }, func(c *Config) { c.MaxSockets = 8193 }, func(c *Config) { c.SocketsPerSource = -1 }, func(c *Config) { c.UpgradesPerMinute = 0 },
		func(c *Config) { c.STUNURLs = make([]string, 9) }, func(c *Config) { c.STUNURLs = []string{"https://test.invalid"} }, func(c *Config) { c.TURNURLs = []string{"turn:127.0.0.1:3478"} }, func(c *Config) { c.HostKey = fixtureToken(32, 3) + "=" },
	} {
		c := base
		m(&c)
		if c.Validate() == nil {
			t.Errorf("accepted invalid config #%d", i)
		}
	}
}

func TestTURNRequiresAuthorizedHostAndIndependentShortLivedSecret(t *testing.T) {
	c := turnConfig()
	if c.Validate() != nil {
		t.Fatal("valid operator config rejected")
	}
	for i, m := range []func(*Config){
		func(c *Config) { c.HostKey = "" }, func(c *Config) { c.TURNSecret = nil }, func(c *Config) { c.TURNSecret = []byte(c.HostKey) }, func(c *Config) { c.TURNSecret = []byte(strings.Repeat("X", 31)) }, func(c *Config) { c.TURNSecret = []byte(strings.Repeat("X", 4097)) }, func(c *Config) { c.TURNSecret = []byte(strings.Repeat("X", 32) + " ") },
		func(c *Config) { c.TURNURLs = nil }, func(c *Config) { c.TURNURLs = []string{"turns:127.0.0.1:5349?transport=udp"} }, func(c *Config) { c.TURNURLs = []string{"turn:alice@127.0.0.1:3478"} }, func(c *Config) { c.TURNTTL = c.ActiveTTL + c.NegotiationTTL + 29*time.Second }, func(c *Config) { c.TURNTTL = 3*time.Hour + 1 },
	} {
		p := c
		m(&p)
		if p.Validate() == nil {
			t.Errorf("accepted bad TURN policy #%d", i)
		}
	}
	now := time.Unix(1700000000, 0)
	left, e := c.ice(now)
	if e != nil {
		t.Fatal("cannot issue ICE credentials")
	}
	right, e := c.ice(now)
	if e != nil || len(left) != 2 || len(right) != 2 {
		t.Fatal("wrong ICE policy")
	}
	if left[0].Username != "" || left[0].Credential != "" || left[1].Username == right[1].Username {
		t.Fatal("ICE credentials not role scoped")
	}
	for _, turn := range []iceServer{left[1], right[1]} {
		expiry, nonce, ok := strings.Cut(turn.Username, ":")
		if !ok || expiry != strconv.FormatInt(now.Add(c.TURNTTL).Unix(), 10) || !canonicalToken(nonce, 16) {
			t.Fatal("incorrect credential expiry or nonce")
		}
		h := hmac.New(sha1.New, c.TURNSecret)
		h.Write([]byte(turn.Username))
		if turn.Credential != base64.StdEncoding.EncodeToString(h.Sum(nil)) {
			t.Fatal("incorrect TURN-REST HMAC")
		}
	}
	body, _ := json.Marshal(left)
	if bytes.Contains(body, c.TURNSecret) || bytes.Contains(body, []byte(c.HostKey)) {
		t.Fatal("server secret in ICE response")
	}
}
