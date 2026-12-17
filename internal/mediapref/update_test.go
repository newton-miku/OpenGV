package mediapref

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSoftwareUpdatePreference(t *testing.T) {
	s := UpdateStore{Path: filepath.Join(t.TempDir(), "updates.json")}
	if on, err := s.Read(); err != nil || !on {
		t.Fatal("missing defaults to automatic")
	}
	for _, val := range []bool{false, true} {
		if err := s.Save(val); err != nil {
			t.Fatal(err)
		}
		if got, err := s.Read(); err != nil || got != val {
			t.Fatal(got, err)
		}
	}
	for _, tc := range []struct {
		raw   string
		on    bool
		valid bool
	}{{"true", true, true}, {" false\r\n", false, true}, {"", false, false}, {"null", false, false}, {"TRUE", false, false}, {"1", false, false}, {"false true", false, false}, {strings.Repeat(" ", maxSize) + "true", false, false}} {
		if err := os.WriteFile(s.Path, []byte(tc.raw), 0600); err != nil {
			t.Fatal(err)
		}
		if got, err := s.Read(); (err == nil) != tc.valid || got != tc.on {
			t.Fatal(got, err)
		}
		if !tc.valid && s.Save(true) == nil {
			t.Fatal("invalid preference overwritten")
		}
	}
}
