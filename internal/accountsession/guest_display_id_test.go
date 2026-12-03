package accountsession

import (
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"opengv/internal/account"
)

func testGuestPublicKey(t *testing.T) string {
	t.Helper()
	key, err := account.NewViewKey()
	if err != nil {
		t.Fatal(err)
	}
	return key.Public()
}

func TestGuestDisplayIDValidatesCacheInputs(t *testing.T) {
	const origin = "https://relay.example.test"
	dir, key := filepath.Join(t.TempDir(), "not-created"), testGuestPublicKey(t)
	for _, id := range []string{"", "12345678", "1234567890", "012345678", "000000000", "12345678a", "+12345678", "123456789\n", " 123456789", "４567891"} {
		if err := SaveGuestDisplayID(dir, origin, key, id); err == nil {
			t.Fatalf("accepted unassigned or malformed ID %q", id)
		}
	}
	for _, bad := range []struct{ dir, origin, key string }{
		{" ", origin, key}, {dir, "https://relay.example.test/path", key},
		{dir, origin, ""}, {dir, origin, "configured-device"}, {dir, origin, key + "="},
		{dir, origin, base64.RawURLEncoding.EncodeToString(make([]byte, 32))},
		{dir, origin, strings.Repeat("A", 42) + "B"}, // noncanonical final base64 bits
	} {
		if err := SaveGuestDisplayID(bad.dir, bad.origin, bad.key, "100000000"); err == nil {
			t.Fatal("saved without a valid directory, origin and public key")
		}
		if id, err := LoadGuestDisplayID(bad.dir, bad.origin, bad.key); err == nil || id != "" {
			t.Fatalf("invalid inputs yielded ID %q, %v", id, err)
		}
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rejected writes created a cache directory: %v", err)
	}
}

func TestGuestDisplayIDUnknownOffline(t *testing.T) {
	const origin = "https://relay.example.test"
	dir, key := filepath.Join(t.TempDir(), "not-created"), testGuestPublicKey(t)
	want := os.ErrNotExist
	if !protectionAvailable {
		want = ErrUnsupported
		if err := SaveGuestDisplayID(dir, origin, key, "999999999"); !errors.Is(err, want) {
			t.Fatalf("unsupported storage pretended to cache a number: %v", err)
		}
	}
	if got, err := LoadGuestDisplayID(dir, origin, key); got != "" || !errors.Is(err, want) {
		t.Fatalf("offline with no assigned number: got %q, %v; want empty, %v", got, err, want)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("lookup created files for an unknown identity: %v", err)
	}
}
