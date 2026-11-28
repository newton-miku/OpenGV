package mediapref

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func firstUseRestart(t *testing.T, s FirstUseStore, want FirstUseState) {
	t.Helper()
	got, err := s.Begin(func() (bool, error) {
		t.Fatal("a saved, versioned decision must not inspect legacy markers again")
		return false, nil
	})
	if err != nil || got != want {
		t.Fatalf("restart: got %+v, %v; want %+v", got, err, want)
	}
}

func TestFirstUseFreshProgressAndReplay(t *testing.T) {
	s := FirstUseStore{filepath.Join(t.TempDir(), "OpenGV", "first-use.json")}
	probes := 0
	state, err := s.Begin(func() (bool, error) { probes++; return false, nil })
	if err != nil || state != (FirstUseState{}) || probes != 1 {
		t.Fatalf("new user: %+v, %v, probes=%d", state, err, probes)
	}
	// No click this run. A later startup-created product marker must not convert
	// this new user into an old one or erase their in-progress page.
	firstUseRestart(t, s, FirstUseState{})
	for _, next := range []FirstUseState{{Step: 1}, {Step: 0}, {Step: 1}, {Step: 2, Dismissed: true}} {
		if err := s.Save(next); err != nil {
			t.Fatal(err)
		}
		firstUseRestart(t, s, next)
	}
	// Completion does not consume the advanced-settings hint. An explicit
	// replay may start on page zero, but neither saved page nor dismissal changes.
	if err := s.Save(FirstUseState{}); err != nil {
		t.Fatal(err)
	}
	firstUseRestart(t, s, FirstUseState{Step: 2, Dismissed: true})
	if err := s.Save(FirstUseState{QualityTipSeen: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(FirstUseState{Step: 1}); err != nil {
		t.Fatal(err)
	}
	firstUseRestart(t, s, FirstUseState{Step: 2, Dismissed: true, QualityTipSeen: true})
	raw, err := os.ReadFile(s.Path)
	if err != nil || strings.TrimSpace(string(raw)) != `{"version":1,"step":2,"dismissed":true,"qualityTipSeen":true}` {
		t.Fatalf("unexpected wire record: %q, %v", raw, err)
	}
}

func TestFirstUseSkipAndLegacyMigration(t *testing.T) {
	quiet := FirstUseState{Dismissed: true, QualityTipSeen: true}
	for _, tc := range []struct {
		name string
		old  bool
	}{{"skipped", false}, {"migrated", true}} {
		t.Run(tc.name, func(t *testing.T) {
			s := FirstUseStore{filepath.Join(t.TempDir(), "first-use.json")}
			got, err := s.Begin(func() (bool, error) { return tc.old, nil })
			if err != nil || (!tc.old && got != (FirstUseState{})) || (tc.old && got != quiet) {
				t.Fatalf("initial: %+v, %v", got, err)
			}
			if !tc.old {
				if err := s.Save(quiet); err != nil {
					t.Fatal(err)
				}
			}
			before, err := os.Stat(s.Path)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Save(FirstUseState{Step: 1}); err != nil {
				t.Fatal(err)
			}
			firstUseRestart(t, s, quiet)
			after, err := os.Stat(s.Path)
			if err != nil || !os.SameFile(before, after) {
				t.Fatalf("replay/restart rewrote an acknowledged record: %v", err)
			}
		})
	}
}

func TestFirstUseInvalidRecordsStayQuietAndUntouched(t *testing.T) {
	s := FirstUseStore{filepath.Join(t.TempDir(), "first-use.json")}
	valid := `{"version":1,"step":1,"dismissed":false,"qualityTipSeen":false}`
	for _, damaged := range []string{
		"", `{`, `{}`, `null`, valid + " 0", strings.Repeat(" ", maxSize+1),
		strings.Replace(valid, `"version":1`, `"version":2`, 1),
		strings.Replace(valid, `"step":1`, `"step":-1`, 1),
		strings.Replace(valid, `"step":1`, `"step":3`, 1),
		strings.Replace(valid, `"step":1`, `"step":null`, 1),
		strings.Replace(valid, `,"qualityTipSeen":false`, "", 1),
		strings.Replace(valid, `"dismissed":false`, `"dismissed":null`, 1),
		strings.Replace(valid, `"qualityTipSeen":false`, `"qualityTipSeen":false,"future":1`, 1),
	} {
		if err := os.WriteFile(s.Path, []byte(damaged), 0600); err != nil {
			t.Fatal(err)
		}
		got, err := s.Begin(func() (bool, error) { t.Fatal("invalid record triggered legacy probe"); return false, nil })
		if !errors.Is(err, errFirstUseFormat) || got != (FirstUseState{Dismissed: true, QualityTipSeen: true}) {
			t.Fatalf("unrecognized record: %+v, %v", got, err)
		}
		if err := s.Save(FirstUseState{Step: 1}); !errors.Is(err, errFirstUseFormat) {
			t.Fatalf("write to unrecognized record: %v", err)
		}
		raw, err := os.ReadFile(s.Path)
		if err != nil || string(raw) != damaged {
			t.Fatalf("unknown version/format was changed: %v", err)
		}
	}
}

func TestFirstUseInvalidStepsAndUncertainProfile(t *testing.T) {
	dir := t.TempDir()
	s := FirstUseStore{filepath.Join(dir, "first-use.json")}
	for _, step := range []int{-1, 3} {
		if s.Save(FirstUseState{Step: step}) == nil {
			t.Fatalf("accepted step %d", step)
		}
	}
	state, err := s.Begin(func() (bool, error) { return false, os.ErrPermission })
	quiet := FirstUseState{Dismissed: true, QualityTipSeen: true}
	if !errors.Is(err, os.ErrPermission) || state != quiet {
		t.Fatalf("uncertain migration should leave the UI quiet: %+v, %v", state, err)
	}
	if _, err := os.Stat(s.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("invalid input or uncertain migration created a record: %v", err)
	}
	blocker := filepath.Join(dir, "not-a-directory")
	if err := os.WriteFile(blocker, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"", dir, filepath.Join(blocker, "first-use.json")} {
		bad := FirstUseStore{path}
		if state, err := bad.Begin(nil); err == nil || state != quiet {
			t.Fatalf("bad path: %+v, %v", state, err)
		}
		if bad.Save(FirstUseState{Step: 1}) == nil {
			t.Fatal("bad path accepted a save")
		}
	}
}
