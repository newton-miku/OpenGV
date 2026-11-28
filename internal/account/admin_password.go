package account

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json/v2"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"golang.org/x/time/rate"
)

const (
	adminCredentialFile     = "admin-credential.json"
	adminCredentialVersion  = 1
	maxAdminCredentialBytes = 4 << 10
	maxAdminPasswordBody    = 4 << 10
)

// Version 1 uses passwordKey: Argon2id v19, 2 passes, 64 MiB, 1 lane,
// 16 random salt bytes, 32 output bytes. Changing that profile requires
// a new file version. Published records are immutable (also a generation ID).
type adminPasswordRecord struct {
	Version  int    `json:"version"`
	Username string `json:"username"`
	Salt     []byte `json:"salt"`
	Hash     []byte `json:"argon2id"`
}

func sameAdminPasswordRecord(a, b *adminPasswordRecord) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Version == b.Version && a.Username == b.Username && bytes.Equal(a.Salt, b.Salt) && bytes.Equal(a.Hash, b.Hash)
}

// Only an absent entry in an accessible account directory means bootstrap.
// Do not follow a link (especially a dangling one) or treat a bad read as
// absence. Decode errors may quote data from the file; never return them.
func readAdminPasswordRecord(directoryPath, username string) (*adminPasswordRecord, error) {
	if directoryPath == "" {
		return nil, errors.New("missing account directory path")
	}
	root, err := os.OpenRoot(filepath.Dir(directoryPath))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	info, err := root.Lstat(adminCredentialFile)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
		return nil, errors.New("administrator credential must be a private regular file")
	}
	f, err := root.Open(adminCredentialFile)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(info, opened) || opened.Size() > maxAdminCredentialBytes {
		return nil, errors.New("administrator credential file changed or exceeds the size limit")
	}
	body, err := io.ReadAll(io.LimitReader(f, maxAdminCredentialBytes+1))
	if err != nil {
		return nil, err
	}
	var rec adminPasswordRecord
	if len(body) > maxAdminCredentialBytes || json.Unmarshal(body, &rec, json.RejectUnknownMembers(true)) != nil ||
		rec.Version != adminCredentialVersion || len(rec.Salt) != 16 || len(rec.Hash) != 32 {
		return nil, errors.New("invalid administrator credential file")
	}
	if rec.Username != username {
		return nil, errors.New("administrator credential username does not match configuration")
	}
	return &rec, nil
}

func saveAdminPasswordRecord(directoryPath string, rec *adminPasswordRecord) error {
	body, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return writePrivateFile(filepath.Join(filepath.Dir(directoryPath), adminCredentialFile), append(body, '\n'), ".admin-credential-*.tmp")
}

// Called with both adminPasswordGate and mu held. Reapplying an identical
// effective credential preserves sessions. Offline recovery requires a fresh
// Server: removing the record from underneath an enabled server is an error.
func (s *Server) configureAdminPasswordLocked(u, bootstrap string) error {
	rec, err := readAdminPasswordRecord(s.path, u)
	if err == nil && rec == nil && s.adminRotated != nil {
		err = errors.New("administrator credential file disappeared; recover offline")
	}
	if err != nil {
		s.adminUser = ""
		clear(s.adminPassword)
		s.adminPassword = nil
		clear(s.adminSessions)
		return err
	}
	var legacy []byte
	if rec == nil {
		sum := sha256.Sum256([]byte(bootstrap))
		legacy = sum[:]
	}
	sameRecord := sameAdminPasswordRecord(s.adminRotated, rec)
	if s.adminUser != u || !sameRecord || !bytes.Equal(s.adminPassword, legacy) {
		clear(s.adminSessions)
	}
	if !sameRecord {
		s.adminRotated = rec
	}
	s.adminUser = u
	clear(s.adminPassword)
	s.adminPassword = legacy
	return nil
}

// A derived candidate is not an authorization. Match against the active
// credential under mu immediately before granting access or issuing a session.
// The bootstrap digest is never persisted or consulted for a rotated admin.
type adminPasswordProof struct {
	username string
	record   *adminPasswordRecord
	key      []byte
}

func deriveAdminPasswordProof(username, password string, rec *adminPasswordRecord) adminPasswordProof {
	if rec != nil {
		return adminPasswordProof{username, rec, passwordKey(password, rec.Salt)}
	}
	sum := sha256.Sum256([]byte(password))
	return adminPasswordProof{username, nil, sum[:]}
}

func (p adminPasswordProof) matchesLocked(s *Server) bool {
	if p.username == "" || p.username != s.adminUser || p.record != s.adminRotated {
		return false
	}
	want := s.adminPassword
	if p.record != nil {
		want = p.record.Hash
	}
	return subtle.ConstantTimeCompare(p.key, want) == 1
}

func validAdminPassword(p string) bool {
	return validPassword(p) && !strings.ContainsAny(p, "\n\r\v\f\u0085\u2028\u2029")
}

type adminPasswordChange struct {
	Current string `json:"currentPassword"`
	New     string `json:"newPassword"`
}

func (s *Server) adminChangePassword(w http.ResponseWriter, r *http.Request) {
	key, ok := adminCookieKey(r)
	if len(r.Header.Values("Authorization")) != 0 || !ok || !s.checkAdminSession(key, true, false) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if r.URL.RawQuery != "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	contentTypes := r.Header.Values("Content-Type")
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if len(contentTypes) != 1 || err != nil || media != "application/json" {
		w.WriteHeader(http.StatusUnsupportedMediaType)
		return
	}
	if r.ContentLength > maxAdminPasswordBody {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxAdminPasswordBody+1))
	defer clear(body)
	if len(body) > maxAdminPasswordBody {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	}
	var req adminPasswordChange
	if err != nil || json.Unmarshal(body, &req, json.RejectUnknownMembers(true)) != nil || !validAdminPassword(req.Current) || !validAdminPassword(req.New) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	status := s.rotateAdminPassword(key, req)
	if status == http.StatusNoContent {
		writeAdminCookie(w, "", time.Unix(1, 0), -1)
	} else if status == http.StatusTooManyRequests {
		w.Header().Set("Retry-After", "10")
	}
	w.WriteHeader(status)
}

func (s *Server) rotateAdminPassword(key adminSessionKey, req adminPasswordChange) int {
	s.mu.Lock()
	if !s.checkAdminSessionLocked(key, true, false) || s.adminUser == "" {
		s.mu.Unlock()
		return http.StatusUnauthorized
	}
	// A single bucket for the one administrator: more cookies or source IPs
	// do not buy more guesses. This budget is separate from sign-in attempts.
	if !allowLoginBucket(s.loginLimits, "admin-password-change", s.now(), rate.Every(10*time.Second), 5) || !s.adminPasswordGate.TryLock() {
		s.mu.Unlock()
		return http.StatusTooManyRequests
	}
	defer s.adminPasswordGate.Unlock()
	username, rec, path := s.adminUser, s.adminRotated, s.path
	s.mu.Unlock()

	proof := deriveAdminPasswordProof(username, req.Current, rec)
	defer clear(proof.key)
	s.mu.Lock()
	status := s.checkAdminRotationLocked(key, proof)
	s.mu.Unlock()
	if status != http.StatusOK {
		return status
	}
	if req.New == req.Current {
		return http.StatusBadRequest
	}
	// Leave missing, corrupt or externally replaced state alone. The daemon
	// owns the directory lock; an operator restoring credentials must stop it.
	onDisk, err := readAdminPasswordRecord(path, username)
	if err != nil || !sameAdminPasswordRecord(rec, onDisk) {
		return http.StatusInternalServerError
	}
	salt := make([]byte, 16)
	rand.Read(salt)
	next := &adminPasswordRecord{Version: adminCredentialVersion, Username: username, Salt: salt, Hash: passwordKey(req.New, salt)}
	return s.commitAdminPassword(key, proof, next)
}

// The KDF gate is still held. Check expiry and the actual credential again
// in the same critical section as persistence and revocation.
func (s *Server) commitAdminPassword(key adminSessionKey, proof adminPasswordProof, next *adminPasswordRecord) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if status := s.checkAdminRotationLocked(key, proof); status != http.StatusOK {
		return status
	}
	if err := saveAdminPasswordRecord(s.path, next); err != nil {
		return http.StatusInternalServerError
	}
	s.adminRotated = next
	clear(s.adminPassword)
	s.adminPassword = nil
	clear(s.adminSessions)
	return http.StatusNoContent
}

func (s *Server) checkAdminRotationLocked(key adminSessionKey, proof adminPasswordProof) int {
	if !s.checkAdminSessionLocked(key, true, false) {
		return http.StatusUnauthorized
	}
	if !proof.matchesLocked(s) {
		return http.StatusForbidden
	}
	return http.StatusOK
}
