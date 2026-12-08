package accountsession

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

var errInvalidGuestDisplayID = errors.New("invalid guest display ID cache")

// On Windows an open reader can prevent replacement. Keep reads and writes
// disjoint in this process; writeProtected atomically publishes the ciphertext.
var guestDisplayIDFiles sync.RWMutex

func guestDisplayIDSlot(dir, origin, publicKey string) (string, [sha256.Size]byte, error) {
	var digest [sha256.Size]byte
	canonical, err := canonicalOrigin(origin)
	if err != nil {
		return "", digest, err
	}
	const keySize = 32 // X25519, in the raw URL-base64 format returned by ViewKey.Public.
	if strings.TrimSpace(dir) == "" || len(publicKey) != base64.RawURLEncoding.EncodedLen(keySize) {
		return "", digest, errInvalidGuestDisplayID
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(publicKey)
	if err != nil || len(raw) != keySize || [keySize]byte(raw) == ([keySize]byte{}) {
		return "", digest, errInvalidGuestDisplayID
	}
	if !protectionAvailable {
		return "", digest, ErrUnsupported
	}
	// Bind both the filename and DPAPI entropy, separately from the seed and login.
	digest = sha256.Sum256([]byte("opengv.guest-display-id/v1\x00" + canonical + "\x00" + publicKey))
	return filepath.Join(dir, "guest-display-id-"+hex.EncodeToString(digest[:])+".bin"), digest, nil
}

// Match the broker device ID format: nine ASCII digits, with no leading zero.
func validGuestDisplayID(id string) bool {
	if len(id) != 9 || id[0] == '0' {
		return false
	}
	for i := range len(id) {
		if id[i] < '0' || id[i] > '9' {
			return false
		}
	}
	return true
}

// LoadGuestDisplayID returns the last broker-assigned public ID for this origin
// and guest public key. A missing slot matches os.ErrNotExist. No ID is returned
// on any error, and lookup never creates a seed, registers a device or opens a lease.
func LoadGuestDisplayID(dir, origin, publicKey string) (string, error) {
	path, entropy, err := guestDisplayIDSlot(dir, origin, publicKey)
	if err != nil {
		return "", err
	}
	guestDisplayIDFiles.RLock()
	defer guestDisplayIDFiles.RUnlock()
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	blob, err := io.ReadAll(io.LimitReader(f, maxFileBytes+1))
	if err != nil {
		return "", err
	}
	if len(blob) == 0 || len(blob) > maxFileBytes {
		return "", errInvalidGuestDisplayID
	}
	plain, err := unprotect(blob, entropy[:])
	if err != nil {
		return "", err
	}
	defer clear(plain)
	id := string(plain)
	if !validGuestDisplayID(id) {
		return "", errInvalidGuestDisplayID
	}
	return id, nil
}

// SaveGuestDisplayID caches only a validated, assigned display number. The
// nine digits are the entire protected payload; they never authorize reception.
func SaveGuestDisplayID(dir, origin, publicKey, id string) error {
	if !validGuestDisplayID(id) {
		return errInvalidGuestDisplayID
	}
	path, entropy, err := guestDisplayIDSlot(dir, origin, publicKey)
	if err != nil {
		return err
	}
	blob, err := protect([]byte(id), entropy[:])
	if err != nil {
		return err
	}
	guestDisplayIDFiles.Lock()
	defer guestDisplayIDFiles.Unlock()
	return writeProtected(path, blob)
}
