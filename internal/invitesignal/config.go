// Package invitesignal implements the v1 consent-gated rendezvous protocol.
// It never resolves/dials ICE or SDP addresses and never handles media or input.
package invitesignal

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"errors"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const NativeOrigin = "https://opengv-host.invalid"

// Config is copied at startup. Secrets must come from server-side configuration.
type Config struct {
	CompactInvites                                                            bool // Explicit opt-in after the viewer site supports #2 fragments.
	ViewerOrigin, SignalHost, HostKey                                         string
	STUNURLs, TURNURLs                                                        []string
	TURNSecret                                                                []byte
	InviteTTL, ApprovalTTL, NegotiationTTL, ActiveTTL, TURNTTL                time.Duration
	MaxRooms, RoomsPerSource, MaxSockets, SocketsPerSource, UpgradesPerMinute int
}

func Defaults() Config {
	return Config{InviteTTL: 5 * time.Minute, ApprovalTTL: 90 * time.Second, NegotiationTTL: 90 * time.Second, ActiveTTL: 30 * time.Minute, TURNTTL: 35 * time.Minute,
		MaxRooms: 256, RoomsPerSource: 8, MaxSockets: 512, SocketsPerSource: 32, UpgradesPerMinute: 60}
}

func newToken(bytes int) (string, error) {
	b := make([]byte, bytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func canonicalToken(s string, n int) bool {
	if len(s) != base64.RawURLEncoding.EncodedLen(n) {
		return false
	}
	b, err := base64.RawURLEncoding.Strict().DecodeString(s)
	return err == nil && len(b) == n && base64.RawURLEncoding.EncodeToString(b) == s
}

// authority accepts only a hostname or IP literal and optional numeric TCP/UDP port.
// No lookup or normalization; the HTTP Host check itself is byte-for-byte exact.
func authority(a string) bool {
	if a == "" || len(a) > 260 || strings.ContainsAny(a, "%/?#@\\") {
		return false
	}
	u, err := url.Parse("//" + a)
	if err != nil || u.Host != a || u.User != nil || u.Hostname() == "" {
		return false
	}
	h := u.Hostname()
	var name string
	if ip, e := netip.ParseAddr(h); e == nil {
		if ip.Zone() != "" {
			return false
		}
		name = h
		if ip.Is6() {
			name = "[" + h + "]"
		}
	} else {
		if len(h) > 253 {
			return false
		}
		for _, label := range strings.Split(h, ".") {
			if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
				return false
			}
			for _, b := range []byte(label) {
				if !(b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '-') {
					return false
				}
			}
		}
		name = h
	}
	if p := u.Port(); p != "" {
		n, e := strconv.Atoi(p)
		if e != nil || n < 1 || n > 65535 || strconv.Itoa(n) != p {
			return false
		}
		name += ":" + p
	}
	return name == a
}

func viewerOrigin(s string) bool {
	u, err := url.Parse(s)
	if err != nil || !authority(u.Host) || s != u.Scheme+"://"+u.Host || strings.EqualFold(u.Hostname(), "opengv-host.invalid") {
		return false
	}
	return u.Scheme == "https" || u.Scheme == "http" && u.Hostname() == "127.0.0.1"
}

func iceURL(s string, turn bool) bool {
	scheme, target, ok := strings.Cut(s, ":")
	if !ok {
		return false
	}
	if !turn {
		return scheme == "stun" && authority(target)
	}
	if scheme != "turn" && scheme != "turns" {
		return false
	}
	a, q, hasQuery := strings.Cut(target, "?")
	return authority(a) && (!hasQuery || q == "transport=tcp" || q == "transport=udp" && scheme == "turn")
}

// Validate checks wire, resource and operator policy before listening.
func (c Config) Validate() error {
	if !viewerOrigin(c.ViewerOrigin) {
		return errors.New("viewer-origin must be an exact HTTPS origin (or http://127.0.0.1 for development)")
	}
	if !authority(c.SignalHost) {
		return errors.New("signal-host must be an exact host[:port]")
	}
	if c.HostKey != "" && !canonicalToken(c.HostKey, 32) {
		return errors.New("host-key-file must contain a canonical 32-byte base64url key")
	}
	if c.InviteTTL <= 0 || c.InviteTTL > 5*time.Minute || c.ApprovalTTL <= 0 || c.ApprovalTTL > 90*time.Second || c.NegotiationTTL <= 0 || c.NegotiationTTL > 3*time.Minute || c.ActiveTTL <= 0 || c.ActiveTTL > 2*time.Hour {
		return errors.New("invalid invite, approval, negotiation or active duration")
	}
	if c.MaxRooms < 1 || c.MaxRooms > 4096 || c.RoomsPerSource < 1 || c.RoomsPerSource > 4096 || c.MaxSockets < 1 || c.MaxSockets > 8192 || c.SocketsPerSource < 1 || c.SocketsPerSource > 8192 || c.UpgradesPerMinute < 1 || c.UpgradesPerMinute > 4096 {
		return errors.New("invalid resource budget")
	}
	if len(c.STUNURLs)+len(c.TURNURLs) > 8 {
		return errors.New("at most eight ICE URLs allowed")
	}
	for _, s := range c.STUNURLs {
		if !iceURL(s, false) {
			return errors.New("invalid STUN URL")
		}
	}
	for _, s := range c.TURNURLs {
		if !iceURL(s, true) {
			return errors.New("invalid TURN URL")
		}
	}
	if len(c.TURNURLs) > 0 {
		if c.HostKey == "" {
			return errors.New("TURN requires native host authentication via host-key-file")
		}
		if len(c.TURNSecret) < 32 || len(c.TURNSecret) > 4096 {
			return errors.New("TURN requires an independent 32-4096 byte server secret")
		}
		rawHost, _ := base64.RawURLEncoding.DecodeString(c.HostKey)
		if hmac.Equal([]byte(c.HostKey), c.TURNSecret) || hmac.Equal(rawHost, c.TURNSecret) {
			return errors.New("host and TURN secrets must differ")
		}
		for _, b := range c.TURNSecret {
			if b < 0x21 || b > 0x7e {
				return errors.New("TURN secret must be printable ASCII without whitespace")
			}
		}
		if c.TURNTTL < c.NegotiationTTL+c.ActiveTTL+30*time.Second || c.TURNTTL > 3*time.Hour {
			return errors.New("turn-ttl must cover negotiation + active + 30s, and be at most 3h")
		}
	} else if len(c.TURNSecret) != 0 {
		return errors.New("TURN secret set without a TURN URL")
	}
	return nil
}

type iceServer struct {
	URLs       []string `json:"urls"`
	Username   string   `json:"username,omitempty"`
	Credential string   `json:"credential,omitempty"`
}

// Issue distinct TURN-REST identities per approved party. The shared key never
// leaves this process. A fresh invitation is required after the active deadline;
// v1 does not renegotiate or extend credentials mid-session.
func (c Config) ice(now time.Time) ([]iceServer, error) {
	servers := make([]iceServer, 0, 2)
	if len(c.STUNURLs) > 0 {
		servers = append(servers, iceServer{URLs: c.STUNURLs})
	}
	if len(c.TURNURLs) > 0 {
		nonce, err := newToken(16)
		if err != nil {
			return nil, err
		}
		name := strconv.FormatInt(now.Add(c.TURNTTL).Unix(), 10) + ":" + nonce
		// HMAC-SHA1 is required for interoperable coturn TURN-REST credentials.
		h := hmac.New(sha1.New, c.TURNSecret)
		h.Write([]byte(name))
		servers = append(servers, iceServer{URLs: c.TURNURLs, Username: name, Credential: base64.StdEncoding.EncodeToString(h.Sum(nil))})
	}
	return servers, nil
}
