// Package hostedinvite runs one foreground, owner-created web assistance round.
// It never listens for a native connection or restarts a closed round.
package hostedinvite

import (
	"context"
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"opengv/internal/proto"
	"opengv/internal/webnative"
)

type Config struct {
	ViewerBase string `json:"viewerBase"`
	HostSignal string `json:"hostSignal"`
}

var (
	errConfig  = errors.New("hosted invite: invalid deployment configuration")
	errInvalid = errors.New("hosted invite: invalid protocol message")
	errSignal  = errors.New("hosted invite: signaling connection ended")
	errDenied  = errors.New("hosted invite: local assistance was not approved")
	errExpired = errors.New("hosted invite: round timed out")
	errMedia   = errors.New("hosted invite: incompatible or unavailable H.264 stream")
	errRTC     = errors.New("hosted invite: WebRTC connection ended")
	errClosed  = errors.New("hosted invite: closed")
	errBusy    = errors.New("hosted invite: service busy")
)

// Validate rejects URLs containing credentials, query parameters or fragments.
// The cleartext fixture is an entirely separate mode: both endpoints must be
// literal IPv4 loopback. There is no insecure TLS option or redirect handling.
func (c Config) Validate() error {
	v, err := endpoint(c.ViewerBase, "https", "http")
	if err != nil {
		return err
	}
	s, err := endpoint(c.HostSignal, "wss", "ws")
	if err != nil {
		return err
	}
	if s.EscapedPath() != "/v1/host" || (v.Scheme == "http") != (s.Scheme == "ws") {
		return errConfig
	}
	return nil
}

func endpoint(raw, secure, plain string) (*url.URL, error) {
	if len(raw) == 0 || len(raw) > 2048 || strings.ContainsAny(raw, "?#\\") {
		return nil, errConfig
	}
	for _, r := range raw {
		if r < 0x21 || r > 0x7e {
			return nil, errConfig
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.User != nil || u.Hostname() == "" || strings.HasSuffix(u.Host, ":") || strings.Contains(u.Host, "%") {
		return nil, errConfig
	}
	if port := u.Port(); port != "" {
		n, e := strconv.ParseUint(port, 10, 16)
		if e != nil || n == 0 {
			return nil, errConfig
		}
	}
	if strings.ContainsAny(u.Path, "\r\n\t\x00\\") {
		return nil, errConfig
	}
	h := u.Hostname()
	if strings.ContainsAny(u.Host, "[]") {
		if net.ParseIP(h) == nil || !strings.Contains(h, ":") {
			return nil, errConfig
		}
	} else if !validDNS(h) {
		return nil, errConfig
	}
	if u.Scheme != secure && (u.Scheme != plain || h != "127.0.0.1") {
		return nil, errConfig
	}
	return u, nil
}

func validDNS(h string) bool {
	if len(h) > 253 {
		return false
	}
	for _, label := range strings.Split(h, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
	}
	return true
}

// Media is an already-authorized native session. Pump owns one Annex B stream
// (key access units include SPS/PPS). Close must unblock Pump and control IO.
type Media interface {
	Info() webnative.Info
	Pump(context.Context, func(bool, []byte) error) error
	Input(proto.InputEvent) error
	RequestKeyframe() error
	Close()
}

// VideoStarter is implemented by the consented, not-yet-capturing native
// adapter. Synthetic/previously configured Media still undergoes the final
// bitstream/offer check. StartVideo is called once, before Pump or Input.
type VideoStarter interface {
	StartVideo(context.Context, proto.InviteVideoTier) error
}

// Acquire must honor cancellation and await actual local permission. It invokes
// waiting synchronously on receipt of native AuthWait, never as a substitute for consent.
type Acquire func(ctx context.Context, waiting func()) (Media, error)

// Event contains an invitation URL only while in state invited. It is a secret
// to present privately to the owner, not a diagnostic or persistent setting.
type Event struct {
	State, URL, Message string
	// ExpiresAt is the local invitation deadline from the validated broker TTL.
	// Only the invited event carries it; it is never included on the wire or in the URL.
	ExpiresAt time.Time `json:"-"`
	// Done signals a terminated round even if a posted UI update is still queued.
	Done <-chan struct{} `json:"-"`
}
