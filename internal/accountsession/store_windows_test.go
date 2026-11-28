package accountsession

import (
	"bytes"
	"errors"
	"os"
	"testing"
	"time"
)

func TestProtectedSessionRestartAndOrigin(t *testing.T) {
	dir := t.TempDir()
	open := func(origin string) *Store {
		t.Helper()
		s, err := New(dir, origin)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	a := open("https://example.test")
	if _, err := a.Load(); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("empty session: %v", err)
	}
	want := Record{Token: "test-token-fix-a-not-a-real-credential", Username: "fixtureuser", DeviceID: "000000123", ExpiresAt: time.Now().Add(time.Hour).UTC().Truncate(time.Second)}
	if err := a.Save(want); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(a.path)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) == 0 || bytes.Contains(raw, []byte(want.Token)) || bytes.Contains(raw, []byte(want.Username)) {
		t.Fatal("session slot does not contain exclusively protected data")
	}
	again := open("https://EXAMPLE.TEST:443/")
	if got, err := again.Load(); err != nil || got != want {
		t.Fatalf("same origin did not reopen session: %v", err)
	}
	b := open("https://example.test:8443")
	if _, err := b.Load(); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("another origin has a session: %v", err)
	}
	if err := os.WriteFile(b.path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := b.Load(); err == nil || got != (Record{}) {
		t.Fatal("a copied ciphertext opened for the wrong origin")
	}
	expired := want
	expired.ExpiresAt = time.Now().Add(-time.Second)
	if err := a.Save(expired); !errors.Is(err, ErrExpired) {
		t.Fatalf("expired record accepted: %v", err)
	}
	if got, err := a.Load(); err != nil || got != want {
		t.Fatalf("rejected save damaged the preceding session: %v", err)
	}
	want.Token = "test-token-fix-b-not-a-real-credential"
	if err := a.Save(want); err != nil {
		t.Fatal(err)
	}
	if got, err := again.Load(); err != nil || got != want {
		t.Fatalf("write-through replacement not visible: %v", err)
	}
	if err := a.Clear(); err != nil {
		t.Fatal(err)
	}
	if _, err := again.Load(); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cleared session returned: %v", err)
	}
}

func TestGuestIdentityPersistsWithoutLogin(t *testing.T) {
	dir := t.TempDir()
	first, err := LoadGuestSeed(dir, "https://example.test")
	if err != nil || first == ([32]byte{}) {
		t.Fatalf("generate protected guest identity: %v", err)
	}
	defer clear(first[:])
	second, err := LoadGuestSeed(dir, "https://EXAMPLE.test:443/")
	defer clear(second[:])
	if err != nil || second != first {
		t.Fatalf("guest identity did not reopen: %v", err)
	}
	different, err := LoadGuestSeed(dir, "https://another.example.test")
	defer clear(different[:])
	if err != nil || different == first {
		t.Fatalf("guest identity reused across origins: %v", err)
	}
}
