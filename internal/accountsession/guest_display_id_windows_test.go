package accountsession

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"opengv/internal/account"
)

// Reopen the installation key exactly as the production guest path does.
func reopenedGuestPublicKey(t *testing.T, dir, origin string) string {
	t.Helper()
	seed, err := LoadGuestSeed(dir, origin)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(seed[:])
	key, err := account.NewGuestViewKey(seed)
	if err != nil {
		t.Fatal(err)
	}
	return key.Public()
}

func TestGuestDisplayIDOfflineRestartAndRotation(t *testing.T) {
	const origin, alias, id = "https://relay.example.test", "https://RELAY.example.test:443/", "100000000"
	dir := t.TempDir()
	key := reopenedGuestPublicKey(t, dir, origin)
	seedName, err := GuestIdentityFilename(origin)
	if err != nil {
		t.Fatal(err)
	}
	seedPath := filepath.Join(dir, seedName)
	before, err := os.ReadFile(seedPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveGuestDisplayID(dir, origin, key, id); err != nil {
		t.Fatal(err)
	}
	// A reopened installation has no lease/login and needs no network to display its ID.
	reopened := reopenedGuestPublicKey(t, dir, alias)
	if got, err := LoadGuestDisplayID(dir, alias, reopened); err != nil || got != id {
		t.Fatalf("offline restart: got %q, %v; want %q", got, err, id)
	}
	after, err := os.ReadFile(seedPath)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("saving/reopening a number rewrote the seed: %v", err)
	}
	if err := SaveGuestDisplayID(dir, alias, reopened, "999999999"); err != nil {
		t.Fatal(err)
	}
	if err := SaveGuestDisplayID(dir, origin, key, "012345678"); err == nil {
		t.Fatal("invalid reassignment was accepted")
	}
	if got, err := LoadGuestDisplayID(dir, origin, key); err != nil || got != "999999999" {
		t.Fatalf("failed update lost the last assigned ID: %q, %v", got, err)
	}
	if err := os.Remove(seedPath); err != nil {
		t.Fatal(err)
	}
	rotated := reopenedGuestPublicKey(t, dir, origin)
	if rotated == key {
		t.Fatal("seed was not rotated")
	}
	if got, err := LoadGuestDisplayID(dir, origin, rotated); got != "" || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("fresh identity inherited an older number: %q, %v", got, err)
	}
}

func TestGuestDisplayIDRejectsSwappedAndDamagedCache(t *testing.T) {
	const origin, otherOrigin, id = "https://relay.example.test", "https://relay.example.test:9443", "123456789"
	dir, key, otherKey := t.TempDir(), testGuestPublicKey(t), testGuestPublicKey(t)
	if err := SaveGuestDisplayID(dir, origin, key, id); err != nil {
		t.Fatal(err)
	}
	path, entropy, err := guestDisplayIDSlot(dir, origin, key)
	if err != nil {
		t.Fatal(err)
	}
	blob, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := unprotect(blob, entropy[:])
	if err != nil || string(plain) != id || bytes.Equal(blob, plain) {
		t.Fatalf("cache must protect exactly the nine digits: %v", err)
	}
	for _, slot := range []struct{ origin, key string }{{otherOrigin, key}, {origin, otherKey}} {
		if got, err := LoadGuestDisplayID(dir, slot.origin, slot.key); got != "" || !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("origin/key selection leaked ID %q, %v", got, err)
		}
		otherPath, _, err := guestDisplayIDSlot(dir, slot.origin, slot.key)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(otherPath, blob, 0600); err != nil {
			t.Fatal(err)
		}
		if got, err := LoadGuestDisplayID(dir, slot.origin, slot.key); err == nil || got != "" {
			t.Fatalf("swapped valid ciphertext reopened under another origin/key: %q, %v", got, err)
		}
	}
	malformed, err := protect([]byte("123456789\n"), entropy[:])
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]byte{nil, []byte(id), blob[:len(blob)/2], make([]byte, maxFileBytes+1), malformed} {
		if err := os.WriteFile(path, bad, 0600); err != nil {
			t.Fatal(err)
		}
		if got, err := LoadGuestDisplayID(dir, origin, key); err == nil || got != "" {
			t.Fatalf("damaged or malformed cache returned ID %q, %v", got, err)
		}
	}
}
