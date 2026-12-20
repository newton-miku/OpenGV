// Package accountsession keeps a remembered account login bound to its service origin.
package accountsession

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var (
	// ErrUnsupported means the platform has no implementation for protected storage.
	ErrUnsupported = errors.New("protected account session storage is unavailable on this platform")
	// ErrExpired also matches os.ErrNotExist: there is no usable session.
	ErrExpired = fmt.Errorf("remembered account session has expired: %w", os.ErrNotExist)
	errInvalid = errors.New("invalid remembered account session")
)

const (
	formatVersion  = 1
	maxRecordBytes = 32 << 10
	maxFileBytes   = 64 << 10 // includes DPAPI overhead
)

// Record holds the resumable token and the identity to verify with the server.
// A password and a short-lived access token are deliberately not separate fields.
type Record struct {
	Token     string    `json:"token"`
	Username  string    `json:"username"`
	DeviceID  string    `json:"device_id"`
	ExpiresAt time.Time `json:"expires_at"`
}

type diskRecord struct {
	Version int `json:"version"`
	Record
}

// Store holds a single session for one account service. Construct it with New.
type Store struct {
	path    string
	entropy [sha256.Size]byte
}

// Multiple Store values can refer to the same slot. Serialize a conditional
// clear with replacement; the main-instance lock covers other processes.
var sessionSlotMu sync.Mutex

// New selects a service-specific slot under dir, without reading or creating files.
// dir should be a per-user application directory shared by installations of the client.
func New(dir, origin string) (*Store, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("account session directory is required")
	}
	key, err := canonicalOrigin(origin)
	if err != nil {
		return nil, err
	}
	if !protectionAvailable {
		return nil, ErrUnsupported
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	// Binding this value into DPAPI as well as the filename prevents swapping
	// encrypted records between services, even under the same Windows account.
	digest := sha256.Sum256([]byte("opengv.accountsession/v1\x00" + key))
	return &Store{path: filepath.Join(dir, "session-"+hex.EncodeToString(digest[:])+".bin"), entropy: digest}, nil
}

func (r Record) validate() error {
	if strings.TrimSpace(r.Token) == "" || strings.TrimSpace(r.Username) == "" || strings.TrimSpace(r.DeviceID) == "" || r.ExpiresAt.IsZero() {
		return errInvalid
	}
	if !time.Now().Before(r.ExpiresAt) {
		return ErrExpired
	}
	return nil
}

// Load returns os.ErrNotExist for an empty slot (possibly wrapped), or ErrExpired
// for an expired token. It never returns partial, corrupt, or expired credentials.
func (s *Store) Load() (Record, error) {
	sessionSlotMu.Lock()
	defer sessionSlotMu.Unlock()
	r, err := s.read()
	if err != nil {
		return Record{}, err
	}
	if err := r.validate(); err != nil {
		return Record{}, err
	}
	return r, nil
}

// read authenticates the protected record but does not check its lifetime.
// Only Load may return a credential to the caller.
func (s *Store) read() (Record, error) {
	f, err := os.Open(s.path)
	if err != nil {
		return Record{}, err
	}
	defer f.Close()
	blob, err := io.ReadAll(io.LimitReader(f, maxFileBytes+1))
	if err != nil {
		return Record{}, err
	}
	if len(blob) == 0 || len(blob) > maxFileBytes {
		return Record{}, errInvalid
	}
	plain, err := unprotect(blob, s.entropy[:])
	if err != nil {
		return Record{}, fmt.Errorf("unprotect remembered account session: %w", err)
	}
	defer clear(plain)
	if len(plain) > maxRecordBytes {
		return Record{}, errInvalid
	}
	var disk diskRecord
	if json.Unmarshal(plain, &disk) != nil || disk.Version != formatVersion {
		return Record{}, errInvalid
	}
	return disk.Record, nil
}

// Save protects the entire record before creating a file. A failed write never
// truncates the previous record; the temporary file also contains only ciphertext.
func (s *Store) Save(r Record) error {
	if err := r.validate(); err != nil {
		return err
	}
	r.ExpiresAt = r.ExpiresAt.UTC()
	plain, err := json.Marshal(diskRecord{Version: formatVersion, Record: r})
	if err != nil {
		return errInvalid
	}
	defer clear(plain)
	if len(plain) > maxRecordBytes {
		return errInvalid
	}
	blob, err := protect(plain, s.entropy[:])
	if err != nil {
		return fmt.Errorf("protect remembered account session: %w", err)
	}
	if len(blob) == 0 || len(blob) > maxFileBytes {
		return errInvalid
	}
	sessionSlotMu.Lock()
	defer sessionSlotMu.Unlock()
	return writeProtected(s.path, blob)
}

func writeProtected(path string, blob []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".session-*.tmp")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if _, err = f.Write(blob); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return replaceFile(name, path)
}

// Clear removes only this origin's slot. An absent record is already cleared.
func (s *Store) Clear() error {
	sessionSlotMu.Lock()
	defer sessionSlotMu.Unlock()
	return s.remove()
}

// ClearIfToken never clears a newer login in response to a stale rejection.
// An empty token is only for cleaning up a slot that still reports ErrExpired.
func (s *Store) ClearIfToken(token string) error {
	sessionSlotMu.Lock()
	defer sessionSlotMu.Unlock()
	r, err := s.read()
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if token == "" {
		if !errors.Is(r.validate(), ErrExpired) {
			return nil
		}
	} else if r.Token != token {
		return nil
	}
	return s.remove()
}

func (s *Store) remove() error {
	err := os.Remove(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
