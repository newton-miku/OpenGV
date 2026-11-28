package account

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"

	"opengv/internal/proto"
)

const webIDBoxKeyInfo = "OpenGV/web-id/fragment-key/v1"
const webIDBoxAADPrefix = "OpenGV/web-id/fragment/v1\n"

var errWebIDBox = errors.New("OpenGV: invalid device-ID handoff")

func webIDBoxRaw(s string, size int) ([]byte, bool) {
	enc := base64.RawURLEncoding.Strict()
	if len(s) != enc.EncodedLen(size) {
		return nil, false
	}
	b, err := enc.DecodeString(s)
	return b, err == nil && len(b) == size && enc.EncodeToString(b) == s
}

func webIDBoxFragmentOK(s string) bool {
	if len(s) != 117 || !strings.HasPrefix(s, "#r=") || s[25:28] != "&t=" || s[71:74] != "&k=" {
		return false
	}
	_, r := webIDBoxRaw(s[3:25], 16)
	_, t := webIDBoxRaw(s[28:71], 32)
	k, ok := webIDBoxRaw(s[74:], 32)
	clear(k)
	return r && t && ok
}

// SealWebIDFragment delivers an existing attended invite to the requesting browser.
// The directory handles ciphertext, not the fragment. Device ownership and local
// consent are separate checks: successfully sealing a fragment grants neither.
func SealWebIDFragment(r WebIDRequest, fragment string) (WebIDEnvelope, error) {
	salt, ok := webIDBoxRaw(r.RequestID, 16)
	raw, keyOK := webIDBoxRaw(r.ViewerKey, 65)
	if !validDeviceID(r.DeviceID) || !ok || !keyOK {
		return WebIDEnvelope{}, errWebIDBox
	}
	// Preserve the deployed v1 accountd and browser contract: exactly 117
	// plaintext bytes + the 16-byte GCM tag. Never send the seed to the directory.
	parts, valid := proto.ParseInviteFragment(fragment)
	if !valid {
		return WebIDEnvelope{}, errWebIDBox
	}
	fragment = parts.LegacyFragment()
	clear(parts.Key[:])
	curve := ecdh.P256()
	viewer, err := curve.NewPublicKey(raw)
	if err != nil {
		return WebIDEnvelope{}, errWebIDBox
	}
	host, err := curve.GenerateKey(rand.Reader)
	if err != nil {
		return WebIDEnvelope{}, errWebIDBox
	}
	shared, err := host.ECDH(viewer)
	if err != nil {
		return WebIDEnvelope{}, errWebIDBox
	}
	defer clear(shared)
	key, err := hkdf.Key(sha256.New, shared, salt, webIDBoxKeyInfo, 32)
	if err != nil {
		return WebIDEnvelope{}, errWebIDBox
	}
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return WebIDEnvelope{}, errWebIDBox
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return WebIDEnvelope{}, errWebIDBox
	}
	iv := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(iv); err != nil {
		return WebIDEnvelope{}, errWebIDBox
	}
	enc := base64.RawURLEncoding
	hostKey := enc.EncodeToString(host.PublicKey().Bytes())
	aad := []byte(webIDBoxAADPrefix + r.DeviceID + "\n" + r.RequestID + "\n" + hostKey)
	plain := []byte(fragment)
	defer clear(plain)
	box := gcm.Seal(nil, iv, plain, aad)
	return WebIDEnvelope{HostKey: hostKey, IV: enc.EncodeToString(iv), Box: enc.EncodeToString(box)}, nil
}
