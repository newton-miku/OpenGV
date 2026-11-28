package messagestate

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestAnnouncementReadVersionsAndScope(t *testing.T) {
	dir := t.TempDir()
	install := filepath.Join(dir, "install")
	id := "0123456789abcdef0123456789abcdef"
	open := func(path, origin string) *Store {
		t.Helper()
		s, err := New(dir, path, origin)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	a := open(install, "https://example.test")
	if got, err := a.Load(); err != nil || len(got) != 0 {
		t.Fatalf("empty state: %v", err)
	}
	if _, err := os.Stat(a.path()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("viewing announcements wrote state: %v", err)
	}
	for _, version := range []uint64{1, 2, 1} {
		if _, err := a.Save([]Mark{{ID: id, Version: version}}, []string{id}); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := open(install, "https://EXAMPLE.TEST:443/").Load(); err != nil || len(got) != 1 || got[id] != 2 {
		t.Fatalf("receipt not retained after reopen, or lowered: %v", err)
	}
	for _, other := range []*Store{open(install, "https://another.example.test"), open(install+"2", "https://example.test")} {
		if got, err := other.Load(); err != nil || len(got) != 0 {
			t.Fatalf("receipt crossed origins or installations: %v", err)
		}
	}
	raw, err := os.ReadFile(a.path())
	if err != nil {
		t.Fatal(err)
	}
	var disk diskState
	if err := json.Unmarshal(raw, &disk); err != nil || disk.Schema != 1 || len(disk.Scopes) != 1 || len(disk.Scopes[a.scope]) != 1 {
		t.Fatalf("unexpected local state schema: %v", err)
	}
	if bytes.Contains(raw, []byte(install)) || bytes.Contains(raw, []byte("example.test")) {
		t.Fatal("scope identifiers were not hashed")
	}
	if _, err := a.Save([]Mark{{ID: id, Version: 3}}, nil); !errors.Is(err, errFormat) {
		t.Fatalf("receipt for invisible item accepted: %v", err)
	}
}

func TestAnnouncementReadCorruptionPreserved(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir, dir, "https://example.test")
	if err != nil {
		t.Fatal(err)
	}
	bad := []byte(`{"schema":0}`)
	if err := os.WriteFile(s.path(), bad, 0600); err != nil {
		t.Fatal(err)
	}
	id := "0123456789abcdef0123456789abcdef"
	if _, err := s.Save([]Mark{{ID: id, Version: 1}}, []string{id}); !errors.Is(err, errFormat) {
		t.Fatalf("corrupt receipt file accepted: %v", err)
	}
	got, err := os.ReadFile(s.path())
	if err != nil || !bytes.Equal(bad, got) {
		t.Fatalf("original receipts were not preserved: %v", err)
	}
}
