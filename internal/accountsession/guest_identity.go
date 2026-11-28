package accountsession

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

var guestIdentityMu sync.Mutex

// GuestIdentityFilename names the existing per-origin file without reading or
// creating an identity. Callers checking for previous use need only Lstat it.
func GuestIdentityFilename(origin string) (string, error) {
	name, _, err := guestIdentitySlot(origin)
	return name, err
}

func guestIdentitySlot(origin string) (string, [sha256.Size]byte, error) {
	key, err := canonicalOrigin(origin)
	if err != nil {
		return "", [sha256.Size]byte{}, errInvalid
	}
	entropy := sha256.Sum256([]byte("opengv.guest-identity/v1\x00" + key))
	return "guest-" + hex.EncodeToString(entropy[:]) + ".bin", entropy, nil
}

// LoadGuestSeed keeps a separate, origin-bound identity for guest reception.
// It contains no account login, lease token or remote-control permission.
// The application main-instance lock serializes callers across processes.
func LoadGuestSeed(dir, origin string) (seed [32]byte, err error) {
	if !protectionAvailable {
		return seed, ErrUnsupported
	}
	name, entropy, err := guestIdentitySlot(origin)
	if err != nil || strings.TrimSpace(dir) == "" {
		return seed, errInvalid
	}
	path := filepath.Join(dir, name)
	guestIdentityMu.Lock()
	defer guestIdentityMu.Unlock()
	if f, err := os.Open(path); err == nil {
		defer f.Close()
		blob, err := io.ReadAll(io.LimitReader(f, maxFileBytes+1))
		if err != nil || len(blob) == 0 || len(blob) > maxFileBytes {
			return seed, errInvalid
		}
		plain, err := unprotect(blob, entropy[:])
		defer clear(plain)
		if err != nil || len(plain) != len(seed) {
			return seed, errInvalid
		}
		copy(seed[:], plain)
		return seed, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return seed, err
	}
	rand.Read(seed[:])
	blob, err := protect(seed[:], entropy[:])
	if err == nil {
		err = writeProtected(path, blob)
	}
	if err != nil {
		return [32]byte{}, err
	}
	return seed, nil
}
