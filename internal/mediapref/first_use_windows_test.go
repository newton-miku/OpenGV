package mediapref

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"golang.org/x/sys/windows"
)

// Only a test fixture is opened: restrict its sharing, without editing ACLs
// or depending on the machine/user running the suite.
func firstUseHoldFile(t *testing.T, path string, share uint32) func() {
	t.Helper()
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, share, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	closeFile := sync.OnceFunc(func() {
		if err := windows.CloseHandle(h); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(closeFile)
	return closeFile
}

func TestFirstUseBlockedReadAndReplacePreserveRecord(t *testing.T) {
	dir := t.TempDir()
	s := FirstUseStore{filepath.Join(dir, "first-use.json")}
	previous := FirstUseState{Step: 1}
	if err := s.Save(previous); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(s.Path)
	if err != nil {
		t.Fatal(err)
	}
	unlock := firstUseHoldFile(t, s.Path, 0)
	got, err := s.Begin(func() (bool, error) { t.Fatal("blocked read triggered legacy migration"); return false, nil })
	if err == nil || got != (FirstUseState{Dismissed: true, QualityTipSeen: true}) {
		t.Fatalf("blocked read did not stay quiet: %+v, %v", got, err)
	}
	unlock()
	// Allow validation reads but deny replacement, so the staged file must
	// be cleaned up and previous bytes must survive the failed commit.
	unlock = firstUseHoldFile(t, s.Path, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE)
	firstUseRestart(t, s, previous)
	if err := s.Save(FirstUseState{Step: 2, Dismissed: true}); err == nil {
		t.Fatal("saved despite an open handle denying replacement")
	}
	unlock()
	after, err := os.ReadFile(s.Path)
	if err != nil || string(after) != string(raw) {
		t.Fatalf("failed replacement altered previous bytes: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != filepath.Base(s.Path) {
		t.Fatalf("staging artifact survived: %v, %v", entries, err)
	}
	if err := s.Save(FirstUseState{Step: 2}); err != nil {
		t.Fatal(err)
	}
	firstUseRestart(t, s, FirstUseState{Step: 2})
}
