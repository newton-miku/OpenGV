package account

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

func TestAdminBearerUsesIssuedDigest(t *testing.T) {
	token, err := generateAdminToken()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := hex.DecodeString(token)
	if err != nil || len(raw) != 32 {
		t.Fatal("invalid generated token")
	}
	stored, err := hashAdminToken(token)
	if err != nil || stored != sha256.Sum256(raw) {
		t.Fatal("wrong stored digest")
	}
	parsed, ok := adminBearerToken([]string{"Bearer " + token})
	if !ok || parsed != stored {
		t.Fatal("bearer verification disagrees with issuance")
	}
	for _, v := range [][]string{nil, {"Basic " + token}, {"Bearer " + token, "Bearer " + token}, {"Bearer " + token[:62]}, {"Bearer " + token + "00"}, {"Bearer " + strings.Repeat("z", 64)}} {
		if _, ok := adminBearerToken(v); ok {
			t.Fatal("malformed authorization accepted")
		}
	}
	for _, v := range []string{"", token[:62], token + "00", strings.Repeat("z", 64)} {
		if _, err := hashAdminToken(v); err == nil {
			t.Fatal("malformed storage token accepted")
		}
	}
}
