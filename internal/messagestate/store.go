// Package messagestate stores local announcement read receipts, never messages
// or credentials. Only an explicit read action writes this file.
package messagestate

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	maxScopes  = 16
	maxMarks   = 256 // twice the largest public feed; retain currently visible IDs first
	maxVisible = 128
	maxBytes   = 512 << 10
)

var errFormat = errors.New("invalid local announcement read state; original preserved")
var errCapacity = errors.New("local announcement read state is full")

type Mark struct {
	ID      string `json:"id"`
	Version uint64 `json:"version"`
}
type diskState struct {
	Schema int               `json:"schema"`
	Scopes map[string][]Mark `json:"scopes"`
}
type Store struct{ dir, scope string }

// New namespaces the OS configuration by installation directory and origin,
// not executable version/name, login, guest identity or machine identifiers.
// The namespace is hashed; neither the path nor the server name is persisted.
func New(configDir, installDir, origin string) (*Store, error) {
	if strings.TrimSpace(configDir) == "" || strings.TrimSpace(installDir) == "" {
		return nil, errFormat
	}
	u, err := url.Parse(strings.TrimSpace(origin))
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") || (u.Path != "" && u.Path != "/") || u.RawPath != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, errFormat
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if port == "" && u.Scheme == "https" {
		port = "443"
	} else if port == "" {
		port = "80"
	}
	install, err := filepath.Abs(installDir)
	if err != nil {
		return nil, err
	}
	if runtime.GOOS == "windows" {
		install = strings.ToLower(install)
	}
	digest := sha256.Sum256([]byte(install + "\x00" + u.Scheme + "://" + net.JoinHostPort(host, port)))
	return &Store{configDir, hex.EncodeToString(digest[:])}, nil
}
func (s *Store) path() string { return filepath.Join(s.dir, "announcement-reads.v1.json") }
func validHex(id string, size int) bool {
	if len(id) != size {
		return false
	}
	for _, c := range []byte(id) {
		if !(c >= 'a' && c <= 'f' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}
func (s *Store) load() (diskState, error) {
	blank := diskState{1, make(map[string][]Mark)}
	f, err := os.Open(s.path())
	if errors.Is(err, os.ErrNotExist) {
		return blank, nil
	}
	if err != nil {
		return blank, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return blank, err
	}
	if len(b) > maxBytes {
		return blank, errFormat
	}
	var state diskState
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if d.Decode(&state) != nil || d.Decode(new(json.RawMessage)) != io.EOF || state.Schema != 1 || state.Scopes == nil || len(state.Scopes) > maxScopes {
		return blank, errFormat
	}
	for scope, marks := range state.Scopes {
		if !validHex(scope, 64) || len(marks) > maxMarks {
			return blank, errFormat
		}
		seen := make(map[string]bool, len(marks))
		for _, m := range marks {
			if !validHex(m.ID, 32) || m.Version == 0 || seen[m.ID] {
				return blank, errFormat
			}
			seen[m.ID] = true
		}
	}
	return state, nil
}
func versions(marks []Mark) map[string]uint64 {
	out := make(map[string]uint64, len(marks))
	for _, m := range marks {
		out[m.ID] = m.Version
	}
	return out
}
func (s *Store) Load() (map[string]uint64, error) {
	state, err := s.load()
	if err != nil {
		return nil, err
	}
	return versions(state.Scopes[s.scope]), nil
}

// Save merges against the latest atomically replaced file while holding an OS
// lock. Concurrent windows cannot roll back newer receipts or clobber another
// installation's state. A corrupt/full file is reported, not reset. Only retired
// IDs are trimmed when the per-origin bound is reached.
func (s *Store) Save(marks []Mark, visible []string) (map[string]uint64, error) {
	if len(marks) == 0 || len(marks) > maxVisible || len(visible) > maxVisible {
		return nil, errFormat
	}
	keep := make(map[string]bool, len(visible))
	for _, id := range visible {
		if !validHex(id, 32) {
			return nil, errFormat
		}
		keep[id] = true
	}
	for _, m := range marks {
		if !keep[m.ID] || m.Version == 0 {
			return nil, errFormat
		}
	}
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(filepath.Join(s.dir, "announcement-reads.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	if err = lockReceipts(lock); err != nil {
		return nil, err
	}
	state, err := s.load()
	if err != nil {
		return nil, err
	}
	old, exists := state.Scopes[s.scope]
	if !exists && len(state.Scopes) == maxScopes {
		return nil, errCapacity
	}
	seen := versions(old)
	changes := make(map[string]uint64, len(marks))
	for _, m := range marks {
		if m.Version > seen[m.ID] {
			changes[m.ID] = m.Version
			seen[m.ID] = m.Version
		}
	}
	if len(changes) == 0 {
		return seen, nil
	}
	next := make([]Mark, 0, len(seen))
	for _, m := range old {
		if changes[m.ID] == 0 {
			next = append(next, m)
		}
	}
	for _, m := range marks {
		if v := changes[m.ID]; v != 0 {
			next = append(next, Mark{m.ID, v})
			delete(changes, m.ID)
		}
	}
	excess := len(next) - maxMarks
	if excess > 0 {
		trim := next[:0]
		for _, m := range next {
			if excess > 0 && !keep[m.ID] {
				excess--
				continue
			}
			trim = append(trim, m)
		}
		next = trim
	}
	state.Scopes[s.scope] = next
	b, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	if len(b) > maxBytes {
		return nil, errCapacity
	}
	tmp, err := os.CreateTemp(s.dir, ".announcement-reads-*")
	if err != nil {
		return nil, err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err = tmp.Write(b); err == nil {
		err = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err != nil {
		return nil, err
	}
	if closeErr != nil {
		return nil, closeErr
	}
	if err = os.Rename(name, s.path()); err != nil {
		return nil, err
	}
	return versions(next), nil
}
