package account

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/crypto/argon2"
)

func credentialPath(s *Server) string {
	return filepath.Join(filepath.Dir(s.path), adminCredentialFile)
}

func assertNoCredentialFile(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("expected an absent rotated credential")
	}
}

func readCredentialBytes(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func verifyCredentialFile(t *testing.T, s *Server, password string) adminPasswordRecord {
	t.Helper()
	path := credentialPath(s)
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Mode().IsRegular() || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatal("persisted credential permissions")
	}
	b := readCredentialBytes(t, path)
	var members map[string]json.RawMessage
	if json.Unmarshal(b, &members) != nil || len(members) != 4 {
		t.Fatal("unexpected persisted credential shape")
	}
	for _, name := range []string{"version", "username", "salt", "argon2id"} {
		if members[name] == nil {
			t.Fatal("missing credential component:", name)
		}
	}
	for _, pass := range []string{password, testWebPass} {
		digest := sha256.Sum256([]byte(pass))
		for _, value := range []string{pass, hex.EncodeToString(digest[:]), base64.StdEncoding.EncodeToString(digest[:])} {
			if bytes.Contains(b, []byte(value)) {
				t.Fatal("plaintext password or fast verifier found in credential file")
			}
		}
	}
	var rec adminPasswordRecord
	if json.Unmarshal(b, &rec) != nil || rec.Version != 1 || rec.Username != testWebUser || len(rec.Salt) != 16 || len(rec.Hash) != 32 {
		t.Fatal("incorrect credential metadata")
	}
	if !bytes.Equal(rec.Hash, argon2.IDKey([]byte(password), rec.Salt, 2, 64*1024, 1, 32)) {
		t.Fatal("stored verifier does not match version-1 Argon2id profile")
	}
	return rec
}

func TestAdminPasswordPersistRestartRotateAgainAndOfflineRecovery(t *testing.T) {
	dataDir := t.TempDir()
	bootstrapPath := filepath.Join(t.TempDir(), "bootstrap.txt")
	bootstrapBytes := []byte(testWebPass + "\n")
	if err := os.WriteFile(bootstrapPath, bootstrapBytes, 0400); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		t.Cleanup(func() { _ = os.Chmod(bootstrapPath, 0600) })
	}
	open := func() *Server {
		t.Helper()
		s, err := OpenServer(dataDir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
	configure := func(s *Server) {
		t.Helper()
		b := readCredentialBytes(t, bootstrapPath)
		if !bytes.Equal(b, bootstrapBytes) {
			t.Fatal("external bootstrap changed")
		}
		if err := s.ConfigureAdmin(testWebUser, strings.TrimSuffix(string(b), "\n"), bytes.Repeat([]byte("t"), 32)); err != nil {
			t.Fatal(err)
		}
	}
	closeSrv := func(s *Server) {
		t.Helper()
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
	s := open()
	configure(s)
	assertNoCredentialFile(t, credentialPath(s))
	web := passwordLogin(t, s, testWebPass, true)
	configure(s) // identical bootstrap: preserve established behavior
	passwordResponse(t, s, passwordHTTP(web.Token, passwordJSON(testWebPass, changedAdminPassword)), 204)
	first := verifyCredentialFile(t, s, changedAdminPassword)
	closeSrv(s)
	s = open()
	passwordBasic(t, s, changedAdminPassword, 401) // a disk file alone does not implicitly enable admin
	configure(s)
	passwordBasic(t, s, testWebPass, 401)
	passwordBasic(t, s, changedAdminPassword, 200)
	const last = "newest rotated credential"
	web = passwordLogin(t, s, changedAdminPassword, true)
	configure(s)
	passwordResponse(t, s, passwordHTTP(web.Token, passwordJSON(testWebPass, last)), 403)
	passwordResponse(t, s, passwordHTTP(web.Token, passwordJSON(changedAdminPassword, last)), 204)
	second := verifyCredentialFile(t, s, last)
	if bytes.Equal(first.Salt, second.Salt) {
		t.Fatal("salt reused across rotations")
	}
	closeSrv(s)
	s = open()
	configure(s)
	passwordBasic(t, s, testWebPass, 401)
	passwordBasic(t, s, changedAdminPassword, 401)
	passwordBasic(t, s, last, 200)
	// Recovery is explicit, with the daemon stopped. Preserve the record for rollback.
	path := credentialPath(s)
	archive := path + ".offline-backup"
	closeSrv(s)
	if err := os.Rename(path, archive); err != nil {
		t.Fatal(err)
	}
	s = open()
	configure(s)
	passwordBasic(t, s, testWebPass, 200)
	passwordBasic(t, s, last, 401)
	assertNoCredentialFile(t, path)
}

func TestAdminPasswordMalformedAndReadFaultsFailClosed(t *testing.T) {
	valid, err := json.Marshal(adminPasswordRecord{1, testWebUser, make([]byte, 16), make([]byte, 32)})
	if err != nil {
		t.Fatal(err)
	}
	str := string(valid)
	secretMarker := "never-return-data-from-file"
	cases := []struct{ name, body string }{
		{"empty", ""}, {"bad JSON", "[" + secretMarker}, {"oversize", strings.Repeat(" ", maxAdminCredentialBytes) + str},
		{"unknown version", strings.Replace(str, "\"version\":1", "\"version\":2", 1)},
		{"other username", strings.Replace(str, testWebUser, "different-admin", 1)},
		{"bad salt", strings.Replace(str, base64.StdEncoding.EncodeToString(make([]byte, 16)), "AA==", 1)},
		{"bad verifier", strings.Replace(str, base64.StdEncoding.EncodeToString(make([]byte, 32)), "AA==", 1)},
		{"unknown member", str[:len(str)-1] + ",\"password\":\"" + secretMarker + "\"}"},
		{"duplicate member", str[:len(str)-1] + ",\"version\":1}"}, {"trailing JSON", str + "null"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newWebTestAccount(t)
			web := passwordLogin(t, s, testWebPass, true)
			path := credentialPath(s)
			if err := os.WriteFile(path, []byte(tc.body), 0600); err != nil {
				t.Fatal(err)
			}
			err := s.ConfigureAdmin(testWebUser, testWebPass, bytes.Repeat([]byte("t"), 32))
			if err == nil || strings.Contains(err.Error(), secretMarker) {
				t.Fatal("expected a sanitized credential error")
			}
			passwordBasic(t, s, testWebPass, 401)
			passwordResponse(t, s, passwordHTTP(web.Token, passwordJSON(testWebPass, changedAdminPassword)), 401)
			if !bytes.Equal(readCredentialBytes(t, path), []byte(tc.body)) {
				t.Fatal("failed load overwrote invalid data")
			}
		})
	}
	// An inaccessible parent must not be confused with a missing file in an accessible directory.
	if _, err := readAdminPasswordRecord(filepath.Join(t.TempDir(), "missing-dir", "directory.json"), testWebUser); err == nil {
		t.Fatal("parent lookup error swallowed")
	}
	t.Run("dangling link", func(t *testing.T) {
		s := newWebTestAccount(t)
		if err := os.Symlink(filepath.Join(t.TempDir(), "absent"), credentialPath(s)); err != nil {
			t.Skip("symlink creation unavailable on this host")
		}
		if err := s.ConfigureAdmin(testWebUser, testWebPass, bytes.Repeat([]byte("t"), 32)); err == nil {
			t.Fatal("dangling link enabled bootstrap")
		}
		passwordBasic(t, s, testWebPass, 401)
	})
	if runtime.GOOS != "windows" {
		t.Run("non-private file", func(t *testing.T) {
			s := newWebTestAccount(t)
			path := credentialPath(s)
			if err := os.WriteFile(path, valid, 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, 0644); err != nil {
				t.Fatal(err)
			}
			if err := s.ConfigureAdmin(testWebUser, testWebPass, bytes.Repeat([]byte("t"), 32)); err == nil {
				t.Fatal("accepted world-readable credential")
			}
			passwordBasic(t, s, testWebPass, 401)
		})
	}
}

func TestAdminPasswordWriteAndReadFailuresPreserveSessions(t *testing.T) {
	s := newWebTestAccount(t)
	original := passwordLogin(t, s, testWebPass, true)
	passwordResponse(t, s, passwordHTTP(original.Token, passwordJSON(testWebPass, changedAdminPassword)), 204)
	web := passwordLogin(t, s, changedAdminPassword, true)
	api := passwordLogin(t, s, changedAdminPassword, false)
	path := credentialPath(s)
	before := readCredentialBytes(t, path)
	rec := s.adminRotated
	archive := path + ".test-backup"
	if err := os.Rename(path, archive); err != nil {
		t.Fatal(err)
	}
	const next = "uncommitted second password"
	failedRequest := func() {
		t.Helper()
		w := passwordResponse(t, s, passwordHTTP(web.Token, passwordJSON(changedAdminPassword, next)), 500)
		if w.Header().Get("Set-Cookie") != "" || w.Body.Len() != 0 {
			t.Fatal("failed request deleted cookie or echoed data")
		}
	}
	failedRequest() // a live rotated file disappeared, never bootstrap
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	failedRequest() // directory instead of a regular credential
	// Force the actual final temp-file rename to fail portably, even under root.
	// Prepare a correct current-password proof and a live cookie, like the HTTP path.
	key, err := hashAdminToken(web.Token)
	if err != nil {
		t.Fatal(err)
	}
	s.adminPasswordGate.Lock()
	proof := deriveAdminPasswordProof(testWebUser, changedAdminPassword, rec)
	salt := bytes.Repeat([]byte{17}, 16)
	status := s.commitAdminPassword(key, proof, &adminPasswordRecord{1, testWebUser, salt, passwordKey(next, salt)})
	clear(proof.key)
	s.adminPasswordGate.Unlock()
	if status != http.StatusInternalServerError || s.adminRotated != rec || s.adminPassword != nil || len(s.adminSessions) != 2 {
		t.Fatal("failed write changed effective auth state")
	}
	if files, err := filepath.Glob(filepath.Join(filepath.Dir(path), ".admin-credential-*.tmp")); err != nil || len(files) != 0 {
		t.Fatal("temporary credential survived failed write")
	}
	if !bytes.Equal(before, readCredentialBytes(t, archive)) {
		t.Fatal("existing credential was modified")
	}
	r := httptest.NewRequest("GET", "https://panel.test/v1/admin/config", nil)
	r.AddCookie(&http.Cookie{Name: adminCookieName, Value: web.Token})
	passwordResponse(t, s, r, 200)
	r = httptest.NewRequest("GET", "https://panel.test/v1/admin/config", nil)
	r.Header.Set("Authorization", "Bearer "+api.Token)
	passwordResponse(t, s, r, 200)
	passwordBasic(t, s, changedAdminPassword, 200)
	passwordBasic(t, s, testWebPass, 401)
	passwordBasic(t, s, next, 401)
	// ConfigureAdmin reports a read fault; even removing the bad entry in-process must not reactivate bootstrap.
	secret := bytes.Repeat([]byte("t"), 32)
	if err := s.ConfigureAdmin(testWebUser, testWebPass, secret); err == nil {
		t.Fatal("read fault lost")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := s.ConfigureAdmin(testWebUser, testWebPass, secret); err == nil {
		t.Fatal("live recovery reenabled bootstrap")
	}
	passwordBasic(t, s, testWebPass, 401)
}
