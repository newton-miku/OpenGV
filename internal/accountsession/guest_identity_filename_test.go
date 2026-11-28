package accountsession

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestGuestIdentityFilenameCompatibility(t *testing.T) {
	const origin = "https://example.test"
	// SHA-256 of the previously released domain separator + canonical origin.
	const want = "guest-6d9e2de95f8bb61a4b919759304602189e4ea0d5e0a01bddd254fec54e606734.bin"
	for _, alias := range []string{origin, "https://EXAMPLE.test:443/", "  https://example.test/  "} {
		if name, err := GuestIdentityFilename(alias); err != nil || name != want {
			t.Fatalf("alias %q names %q, %v; want old slot %q", alias, name, err, want)
		}
	}
	for _, invalid := range []string{"", "not-an-origin", "https://example.test/path", "http://example.test", "https://user@example.test"} {
		if name, err := GuestIdentityFilename(invalid); !errors.Is(err, errInvalid) || name != "" {
			t.Fatalf("invalid origin %q produced %q, %v", invalid, name, err)
		}
	}
	if other, err := GuestIdentityFilename("https://example.test:8443"); err != nil || other == want || filepath.Base(other) != other {
		t.Fatalf("invalid separation of service slots: %q, %v", other, err)
	}
	if !protectionAvailable {
		return // Platform-independent filename checks above still run.
	}
	dir := t.TempDir()
	seed, err := LoadGuestSeed(dir, origin)
	defer clear(seed[:])
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(filepath.Join(dir, want))
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		t.Fatalf("loader did not create the advertised legacy slot: %v", err)
	}
}
