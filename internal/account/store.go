package account

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/crypto/argon2"
)

const (
	directoryVersion = 1
	maxDirectorySize = 16 << 20
	maxAccounts      = 4096
)

var ErrUserExists = errors.New("账户已存在")

type directory struct {
	Version int                   `json:"version"`
	Users   map[string]storedUser `json:"users"`
}

type storedUser struct {
	Salt    []byte                  `json:"salt"`
	Hash    []byte                  `json:"passwordHash"`
	Devices map[string]storedDevice `json:"devices"` // keyed by SHA-256 of installation secret
}

type storedDevice struct {
	ID        string           `json:"id"`
	Name      string           `json:"name"`
	LastLogin int64            `json:"lastLogin,omitempty"` // Unix seconds; zero means a legacy registration
	Inventory *deviceInventory `json:"inventory,omitempty"`
	Login     *storedLogin     `json:"login,omitempty"`
	// An account-only preference. Existing diagnostic records start private.
	ProfileSharing ProfileSharing `json:"profileSharing,omitzero"`
}

func passwordKey(password string, salt []byte) []byte {
	return argon2.IDKey([]byte(password), salt, 2, 64*1024, 1, 32)
}

func newStoredUser(password string) storedUser {
	salt := make([]byte, 16)
	rand.Read(salt)
	return storedUser{Salt: salt, Hash: passwordKey(password, salt), Devices: map[string]storedDevice{}}
}

func readDirectory(path string) (directory, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return directory{Version: directoryVersion, Users: map[string]storedUser{}}, nil
	}
	if err != nil {
		return directory{}, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxDirectorySize+1))
	if err != nil {
		return directory{}, err
	}
	var out directory
	if len(b) > maxDirectorySize || json.Unmarshal(b, &out) != nil || !out.valid() {
		return directory{}, errors.New("invalid account database; original file was not modified")
	}
	return out, nil
}

func (d directory) valid() bool {
	if d.Version != directoryVersion || d.Users == nil || len(d.Users) > maxAccounts {
		return false
	}
	ids := make(map[string]bool)
	logins := make(map[tokenHash]bool)
	for name, u := range d.Users {
		normalized, ok := normalizeUsername(name)
		if !ok || name != normalized || len(u.Salt) != 16 || len(u.Hash) != 32 || u.Devices == nil || len(u.Devices) > MaxDevices {
			return false
		}
		for key, dev := range u.Devices {
			_, err := hex.DecodeString(key)
			name, ok := normalizeDeviceName(dev.Name)
			if len(key) != 64 || err != nil || !validDeviceID(dev.ID) || ids[dev.ID] || !ok || name != dev.Name || dev.LastLogin < 0 || (dev.Inventory != nil && !dev.Inventory.valid()) {
				return false
			}
			if l := dev.Login; l != nil {
				hash, ok := l.key()
				issued := time.Unix(dev.LastLogin, 0)
				if !ok || logins[hash] || !l.ExpiresAt.After(issued) || !l.ExpiresAt.Before(issued.Add(tokenLifetime+time.Second)) {
					return false
				}
				logins[hash] = true
			}
			ids[dev.ID] = true
		}
	}
	return true
}

func (d directory) withUser(name string, u storedUser) directory {
	d.Users = maps.Clone(d.Users)
	d.Users[name] = u
	return d
}

func writeDirectory(path string, d directory) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(d); err != nil {
		return err
	}
	if buf.Len() > maxDirectorySize {
		return errors.New("account database size limit reached")
	}
	return writePrivateFile(path, buf.Bytes(), ".directory-*.tmp")
}

func writePrivateFile(path string, body []byte, tempPattern string) error {
	f, err := os.CreateTemp(filepath.Dir(path), tempPattern)
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(body)
	if writeErr == nil {
		writeErr = f.Sync()
	}
	closeErr := f.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func openDirectory(dir string) (path string, lock *os.File, data directory, err error) {
	if dir == "" {
		return "", nil, data, errors.New("missing data directory")
	}
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	lock, err = os.OpenFile(filepath.Join(dir, "directory.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return
	}
	if err = lockDirectoryFile(lock); err != nil {
		lock.Close()
		return "", nil, data, fmt.Errorf("account directory already in use or lock unavailable: %w", err)
	}
	path = filepath.Join(dir, "directory.json")
	data, err = readDirectory(path)
	if err != nil {
		lock.Close()
		return "", nil, directory{}, err
	}
	return
}
