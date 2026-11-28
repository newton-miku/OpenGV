package account

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"

	"opengv/internal/proto"
)

func TestCompactWebIDKeepsDeployedEnvelope(t *testing.T) {
	raw := base64.RawURLEncoding
	viewer, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	r := WebIDRequest{DeviceID: "123456789", RequestID: raw.EncodeToString(make([]byte, 16)), ViewerKey: raw.EncodeToString(viewer.PublicKey().Bytes())}
	compact, parts, err := proto.NewCompactInvite(raw.EncodeToString(bytes.Repeat([]byte{9}, 16)))
	if err != nil {
		t.Fatal("could not create invitation")
	}
	env, err := SealWebIDFragment(r, compact)
	if err != nil || !validWebIDEnvelope(env) {
		t.Fatal("existing accountd envelope validator rejected compact handoff")
	}
	box, err := raw.DecodeString(env.Box)
	if err != nil || len(box) != 133 {
		t.Fatal("unexpected ciphertext size")
	}
	fragment, err := OpenWebIDEnvelope(viewer, r.DeviceID, r.RequestID, env)
	if err != nil || len(fragment) != 117 || fragment != parts.LegacyFragment() || fragment == compact {
		t.Fatal("legacy viewer cannot open normalized invitation")
	}
}

func TestWebIDFragmentBoxRoundTrip(t *testing.T) {
	raw := base64.RawURLEncoding
	viewer, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := bytes.Repeat([]byte{8}, 16)
	r := WebIDRequest{DeviceID: "123456789", RequestID: raw.EncodeToString(id), ViewerKey: raw.EncodeToString(viewer.PublicKey().Bytes())}
	fragment := "#r=" + raw.EncodeToString(bytes.Repeat([]byte{1}, 16)) + "&t=" + raw.EncodeToString(bytes.Repeat([]byte{2}, 32)) + "&k=" + raw.EncodeToString(bytes.Repeat([]byte{3}, 32))
	a, err := SealWebIDFragment(r, fragment)
	if err != nil {
		t.Fatal(err)
	}
	b, err := SealWebIDFragment(r, fragment)
	if err != nil || a.HostKey == b.HostKey || a.IV == b.IV || a.Box == b.Box {
		t.Fatal("expected independent host key, nonce and envelope")
	}
	pub, err := raw.DecodeString(a.HostKey)
	if err != nil {
		t.Fatal(err)
	}
	peer, err := ecdh.P256().NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := viewer.ECDH(peer)
	if err != nil {
		t.Fatal(err)
	}
	key, err := hkdf.Key(sha256.New, shared, id, "OpenGV/web-id/fragment-key/v1", 32)
	if err != nil {
		t.Fatal(err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	iv, err := raw.DecodeString(a.IV)
	if err != nil || len(iv) != 12 {
		t.Fatal("invalid nonce")
	}
	box, err := raw.DecodeString(a.Box)
	if err != nil || len(box) != 133 {
		t.Fatal("invalid ciphertext length")
	}
	aad := []byte("OpenGV/web-id/fragment/v1\n" + r.DeviceID + "\n" + r.RequestID + "\n" + a.HostKey)
	plain, err := gcm.Open(nil, iv, box, aad)
	if err != nil || string(plain) != fragment {
		t.Fatal("independent receiver rejected the valid fragment")
	}
	aad[len(aad)-1] ^= 1
	if _, err = gcm.Open(nil, iv, box, aad); err == nil {
		t.Fatal("identity not authenticated")
	}
	for _, wrong := range []string{"", "https://example.invalid/" + fragment, fragment + "!", strings.Replace(fragment, "&t=", "?t=", 1), fragment[:len(fragment)-1] + "B"} {
		if _, err := SealWebIDFragment(r, wrong); err == nil {
			t.Fatal("invalid invite accepted")
		}
	}
	for _, bad := range []WebIDRequest{{DeviceID: "012345678", RequestID: r.RequestID, ViewerKey: r.ViewerKey}, {DeviceID: r.DeviceID, RequestID: r.RequestID + "=", ViewerKey: r.ViewerKey}, {DeviceID: r.DeviceID, RequestID: r.RequestID, ViewerKey: raw.EncodeToString(make([]byte, 65))}} {
		if _, err := SealWebIDFragment(bad, fragment); err == nil {
			t.Fatal("invalid request accepted")
		}
	}
}
