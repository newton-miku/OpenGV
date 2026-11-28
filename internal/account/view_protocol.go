package account

import (
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
	"time"
)

const (
	// A receiving device must renew its explicit opt-in while the UI is active.
	ViewReceiverHeartbeat   = 15 * time.Second
	viewReceiverTTL         = 3 * ViewReceiverHeartbeat
	viewRequestTTL          = 90 * time.Second
	viewExchangeTTL         = 60 * time.Second
	maxViewInvites          = 128
	maxViewInvitesPerDevice = 4
	maxViewSignal           = 128 << 10
	maxViewSignalJSON       = maxViewSignal + 1024
)

var (
	ErrViewUnavailable = errors.New("观看邀请不可用，或对方尚未开启接收")
	ErrViewConflict    = errors.New("观看邀请当前阶段不支持此操作")
)

type ViewState string

const (
	ViewPending  ViewState = "pending"
	ViewAccepted ViewState = "accepted"
	ViewDeclined ViewState = "declined"
)

type ViewSignalKind string

const (
	ViewOffer  ViewSignalKind = "offer"
	ViewAnswer ViewSignalKind = "answer"
)

func (k ViewSignalKind) valid() bool { return k == ViewOffer || k == ViewAnswer }

// ViewDevice is taken from an authenticated enrollment, not from the request body.
type ViewDevice struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ViewInvitation is a signaling record. Even an accepted invitation is not a
// desktop session and does not authorize media, keyboard, or file operations.
type ViewInvitation struct {
	ID          string     `json:"id"`
	Viewer      ViewDevice `json:"viewer"`
	Receiver    ViewDevice `json:"receiver"`
	State       ViewState  `json:"state"`
	ExpiresAt   time.Time  `json:"expiresAt"`
	ViewerKey   string     `json:"viewerKey,omitempty"`
	ReceiverKey string     `json:"receiverKey,omitempty"`
}

type viewInviteRequest struct {
	DeviceID  string `json:"deviceId"`
	PublicKey string `json:"publicKey"`
}

type viewDecisionRequest struct {
	Decision  string `json:"decision"`
	PublicKey string `json:"publicKey,omitempty"`
}

type viewSignalBody struct {
	Blob string `json:"blob"`
}

func validViewDevice(d ViewDevice) bool {
	name, ok := normalizeDeviceName(d.Name)
	return ok && name == d.Name && validDeviceID(d.ID)
}

func validViewInvitation(v ViewInvitation) bool {
	if !ValidSecret(v.ID) || !validViewDevice(v.Viewer) || !validViewDevice(v.Receiver) || v.Viewer.ID == v.Receiver.ID || v.ExpiresAt.IsZero() {
		return false
	}
	switch v.State {
	case ViewPending, ViewDeclined:
		return v.ViewerKey == "" && v.ReceiverKey == ""
	case ViewAccepted:
		return v.ViewerKey != v.ReceiverKey && validViewPublicKey(v.ViewerKey) && validViewPublicKey(v.ReceiverKey)
	default:
		return false
	}
}

func validViewSignal(s string) bool {
	if len(s) == 0 || len(s) > maxViewSignal || strings.ContainsAny(s, "\r\n") {
		return false
	}
	_, err := base64.RawURLEncoding.Strict().DecodeString(s)
	return err == nil
}

func parseViewPublicKey(s string) (*ecdh.PublicKey, error) {
	if !ValidSecret(s) {
		return nil, ErrViewConflict
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(s)
	if err != nil || [32]byte(raw) == ([32]byte{}) {
		return nil, ErrViewConflict
	}
	return ecdh.X25519().NewPublicKey(raw)
}

func validViewPublicKey(s string) bool {
	_, err := parseViewPublicKey(s)
	return err == nil
}

// ViewKey stays with one endpoint; use a new key for every invitation. The
// HTTPS rendezvous service authenticates the association with enrolled devices,
// so that service must be trusted to bind the two public keys correctly.
type ViewKey struct{ private *ecdh.PrivateKey }

func NewViewKey() (*ViewKey, error) {
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return &ViewKey{private: k}, nil
}

func (k *ViewKey) Public() string {
	if k == nil || k.private == nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(k.private.PublicKey().Bytes())
}

// Derive binds a fresh paired-view secret to both roles and this invitation.
// The service receives public keys and opaque signal envelopes, not this secret.
func (k *ViewKey) Derive(v ViewInvitation) ([32]byte, error) {
	return k.derivePaired(v, "OpenGV account viewing / 1|", ErrViewConflict)
}

func (k *ViewKey) derivePaired(v ViewInvitation, domain string, conflict error) ([32]byte, error) {
	var out [32]byte
	if k == nil || k.private == nil || v.State != ViewAccepted || !validViewInvitation(v) {
		return out, conflict
	}
	var other string
	switch k.Public() {
	case v.ViewerKey:
		other = v.ReceiverKey
	case v.ReceiverKey:
		other = v.ViewerKey
	default:
		return out, conflict
	}
	peer, err := parseViewPublicKey(other)
	if err != nil {
		return out, conflict
	}
	raw, err := k.private.ECDH(peer)
	if err != nil {
		return out, conflict
	}
	info := domain + v.Viewer.ID + "|" + v.Receiver.ID + "|" + v.ViewerKey + "|" + v.ReceiverKey
	secret, err := hkdf.Key(sha256.New, raw, []byte(v.ID), info, len(out))
	clear(raw)
	if err != nil {
		return out, err
	}
	copy(out[:], secret)
	clear(secret)
	return out, nil
}
