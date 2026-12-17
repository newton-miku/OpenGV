package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"

	"opengv/internal/updatesig"
)

func TestSignUpdate(t *testing.T) {
	pub, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	key := base64.StdEncoding.EncodeToString(private.Seed())
	const tag = "v1.2.3-beta10"
	sig, err := sign(tag, key, pub, strings.NewReader("image"))
	if err != nil || !ed25519.Verify(pub, updatesig.Message(tag, 5, sha256.Sum256([]byte("image"))), sig) {
		t.Fatal("invalid signature")
	}
	for _, tc := range []struct {
		version, key, data string
		pub                ed25519.PublicKey
	}{
		{tag, key, "image", updatesig.PublicKey()},
		{tag, "invalid", "image", pub},
		{"v2\nabc", key, "image", pub},
		{tag, key, "", pub},
	} {
		if _, err := sign(tc.version, tc.key, tc.pub, strings.NewReader(tc.data)); err == nil {
			t.Fatal("signed an invalid release")
		}
	}
}
