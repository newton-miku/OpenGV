package proto

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"strings"
)

const inviteSeedSize = 16 // 128 bits of CSPRNG entropy; not a human-entered code.
const inviteRoomSize = 16 // Independent CSPRNG bytes minted by the broker.
const compactInvitePrefix = "#2."
const inviteDomain = "OpenGV/hosted-invite/v2/"

var inviteB64 = base64.RawURLEncoding.Strict()

// InviteParts is local endpoint material. Only Room and Ticket belong on the broker wire.
type InviteParts struct {
	Room, Ticket string
	Key          [32]byte `json:"-"` // Never serialize the endpoint key.
}

func (p *InviteParts) LegacyFragment() string {
	return "#r=" + p.Room + "&t=" + p.Ticket + "&k=" + inviteB64.EncodeToString(p.Key[:])
}

func inviteToken(s string, size int) ([]byte, bool) {
	if len(s) != inviteB64.EncodedLen(size) {
		return nil, false
	}
	b, err := inviteB64.DecodeString(s)
	return b, err == nil && len(b) == size && inviteB64.EncodeToString(b) == s
}

func deriveInvite(seed []byte, room string) InviteParts {
	field := func(label string) []byte {
		m := hmac.New(sha256.New, seed)
		io.WriteString(m, inviteDomain+label+"\n"+room)
		return m.Sum(nil)
	}
	t, k := field("ticket"), field("key")
	p := InviteParts{Room: room, Ticket: inviteB64.EncodeToString(t)}
	copy(p.Key[:], k)
	clear(k)
	clear(t)
	return p
}

// NewCompactInvite binds fresh private endpoint material to a broker-minted room.
// A host cannot choose a previous room or register an expired invitation again.
func NewCompactInvite(room string) (string, InviteParts, error) {
	r, valid := inviteToken(room, inviteRoomSize)
	if !valid {
		return "", InviteParts{}, errors.New("invalid invitation room")
	}
	var payload [inviteSeedSize + inviteRoomSize]byte
	defer clear(payload[:])
	seed := payload[:inviteSeedSize]
	if _, err := rand.Read(seed); err != nil {
		return "", InviteParts{}, err
	}
	copy(payload[inviteSeedSize:], r)
	return compactInvitePrefix + inviteB64.EncodeToString(payload[:]), deriveInvite(seed, room), nil
}

// ParseInviteFragment accepts only exact, canonical compact or legacy fragments (not URLs).
func ParseInviteFragment(fragment string) (InviteParts, bool) {
	if encoded, ok := strings.CutPrefix(fragment, compactInvitePrefix); ok {
		payload, valid := inviteToken(encoded, inviteSeedSize+inviteRoomSize)
		defer clear(payload)
		if !valid {
			return InviteParts{}, false
		}
		return deriveInvite(payload[:inviteSeedSize], inviteB64.EncodeToString(payload[inviteSeedSize:])), true
	}
	if len(fragment) != 117 || !strings.HasPrefix(fragment, "#r=") || fragment[25:28] != "&t=" || fragment[71:74] != "&k=" {
		return InviteParts{}, false
	}
	r, t := fragment[3:25], fragment[28:71]
	rb, rOK := inviteToken(r, 16)
	tb, tOK := inviteToken(t, 32)
	k, kOK := inviteToken(fragment[74:], 32)
	clear(rb)
	clear(tb)
	defer clear(k)
	if !rOK || !tOK || !kOK {
		return InviteParts{}, false
	}
	p := InviteParts{Room: r, Ticket: t}
	copy(p.Key[:], k)
	return p, true
}
