package nat

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

const (
	maxProbeSDP        = 48 << 10
	MaxProbeSignalSize = 128 << 10
	probeSignalTTL     = 4 * time.Minute
	probeClockSkew     = 30 * time.Second
	probeSignalAAD     = "OpenGV path check / 1"
)

// ProbeKey is a one-time, out-of-band pairing secret. It is not a device
// credential and must not be derived from a short access password.
type ProbeKey [32]byte

func GenerateProbeKey() (ProbeKey, error) {
	var key ProbeKey
	_, err := rand.Read(key[:])
	return key, err
}

func ParseProbeKey(text string) (ProbeKey, error) {
	var key ProbeKey
	text = strings.TrimSpace(text)
	if len(text) != hex.EncodedLen(len(key)) {
		return key, errors.New("pairing key must be 64 hex characters")
	}
	if _, err := hex.Decode(key[:], []byte(text)); err != nil || key == (ProbeKey{}) {
		return ProbeKey{}, errors.New("invalid pairing key")
	}
	return key, nil
}

type probeSignal struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	At   int64  `json:"at"`
	SDP  string `json:"sdp"`
}

func newProbeID() (string, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(id[:]), nil
}

func probeAEAD(key ProbeKey) (cipher.AEAD, error) {
	if key == (ProbeKey{}) {
		return nil, errors.New("missing pairing key")
	}
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func sealProbeSignal(key ProbeKey, s probeSignal) (string, error) {
	return sealPairedSignal(key, probeSignalAAD, s)
}

func sealPairedSignal(key ProbeKey, domain string, s probeSignal) (string, error) {
	if len(s.SDP) == 0 || len(s.SDP) > maxProbeSDP {
		return "", errors.New("invalid local description length")
	}
	c, err := probeAEAD(key)
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(c.Seal(nil, nil, raw, []byte(domain)))
	if len(token) > MaxProbeSignalSize {
		return "", errors.New("local signal exceeds the size limit")
	}
	return token, nil
}

func openProbeSignal(key ProbeKey, token, kind, wantID string, now time.Time) (probeSignal, error) {
	return openPairedSignal(key, probeSignalAAD, token, kind, wantID, now)
}

func openPairedSignal(key ProbeKey, domain, token, kind, wantID string, now time.Time) (probeSignal, error) {
	if len(token) == 0 || len(token) > MaxProbeSignalSize {
		return probeSignal{}, errors.New("invalid peer signal length")
	}
	c, err := probeAEAD(key)
	if err != nil {
		return probeSignal{}, err
	}
	sealed, err := base64.RawURLEncoding.Strict().DecodeString(token)
	if err != nil {
		return probeSignal{}, errors.New("invalid peer signal encoding")
	}
	raw, err := c.Open(nil, nil, sealed, []byte(domain))
	if err != nil {
		return probeSignal{}, errors.New("peer signal authentication failed")
	}
	var s probeSignal
	if err := json.Unmarshal(raw, &s); err != nil || len(s.SDP) == 0 || len(s.SDP) > maxProbeSDP {
		return probeSignal{}, errors.New("invalid peer description")
	}
	var id [16]byte
	if len(s.ID) != hex.EncodedLen(len(id)) {
		return probeSignal{}, errors.New("invalid probe identifier")
	}
	if _, err := hex.Decode(id[:], []byte(s.ID)); err != nil || s.Kind != kind || (wantID != "" && s.ID != wantID) {
		return probeSignal{}, errors.New("peer signal does not match this probe")
	}
	at := time.Unix(s.At, 0)
	if at.Before(now.Add(-probeSignalTTL)) || at.After(now.Add(probeClockSkew)) {
		return probeSignal{}, errors.New("peer signal expired or device clocks disagree")
	}
	return s, nil
}
