package mediapref

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMissingAndRoundTrip(t *testing.T) {
	s := Store{filepath.Join(t.TempDir(), "OpenGV", "media-preferences.json")}
	if v, e := s.Read(); e != nil || v != (Prefs{}) {
		t.Fatalf("default: %+v %v", v, e)
	}
	if _, e := os.Stat(filepath.Dir(s.Path)); !os.IsNotExist(e) {
		t.Fatal("reading created state")
	}
	for _, want := range []Prefs{{StillPacing: true}, {PreferHardwareDecode: true}, {}} {
		if e := s.Save(want); e != nil {
			t.Fatal(e)
		}
		got, e := s.Read()
		if got != want || e != nil {
			t.Fatalf("%+v %v", got, e)
		}
	}
	entries, err := os.ReadDir(filepath.Dir(s.Path))
	if err != nil || len(entries) != 1 {
		t.Fatalf("unexpected temp state: %v %v", entries, err)
	}
}

func TestUnexpectedFormatStaysUntouched(t *testing.T) {
	s := Store{filepath.Join(t.TempDir(), "media.json")}
	for _, damaged := range []string{
		`null`, `{}`, `{"version":1,`,
		`{"version":2,"still_pacing":true,"prefer_hardware_decode":true}`,
		`{"version":1,"still_pacing":true}`,
		`{"version":1,"prefer_hardware_decode":true}`,
		`{"version":1,"still_pacing":null,"prefer_hardware_decode":true}`,
		`{"version":1,"still_pacing":true,"prefer_hardware_decode":false} 0`,
		`{"version":1,"still_pacing":true,"prefer_hardware_decode":true,"peer":"other"}`,
		strings.Repeat(" ", maxSize+1),
	} {
		if err := os.WriteFile(s.Path, []byte(damaged), 0600); err != nil {
			t.Fatal(err)
		}
		if v, e := s.Read(); e == nil || v != (Prefs{}) {
			t.Fatalf("broken settings became %+v", v)
		}
		if v, e := s.ReadRecommended(); e == nil || v != (Prefs{}) {
			t.Fatalf("invalid record inherited recommendations: %+v %v", v, e)
		}
		if e := s.Save(Prefs{StillPacing: true}); e == nil {
			t.Fatal("overwrote unknown document")
		}
		data, _ := os.ReadFile(s.Path)
		if string(data) != damaged {
			t.Fatal("failed save changed old preferences")
		}
	}
}

func TestOverridesDoNotLeakBetweenSwitches(t *testing.T) {
	for _, tc := range []struct {
		raw     string
		enabled bool
	}{{"", false}, {"0", false}, {"true", false}, {"1 ", false}, {"1", true}} {
		val := Resolve(Prefs{StillPacing: true, PreferHardwareDecode: true}, func(k string) (string, bool) { return tc.raw, k == StillEnv })
		if !val.StillForced || val.StillPacing != tc.enabled || val.DecodeForced || !val.PreferHardwareDecode {
			t.Fatalf("%q => %+v", tc.raw, val)
		}
	}
	val := Resolve(Prefs{}, func(k string) (string, bool) { return "1", k == DecodeEnv })
	if !val.DecodeForced || !val.PreferHardwareDecode || val.StillPacing || val.StillForced {
		t.Fatal(val)
	}
}

func TestWindowsPreferencesReadByFollowingSessions(t *testing.T) {
	root := t.TempDir()
	t.Setenv("APPDATA", root)
	t.Setenv("XDG_CONFIG_HOME", root)
	for _, k := range []string{StillEnv, DecodeEnv} {
		t.Setenv(k, "")
		if e := os.Unsetenv(k); e != nil {
			t.Fatal(e)
		}
	}
	s, e := LocalStore()
	if e != nil {
		t.Fatal(e)
	}
	if s.Path != filepath.Join(root, "OpenGV", "media-preferences.json") {
		t.Fatal(s.Path)
	}
	if !StillPacing() || !PreferHardwareDecode() {
		t.Fatal("fresh session should allow automatic still pacing and accelerated decode")
	}
	t.Run("override fresh recommendation", func(t *testing.T) {
		t.Setenv(StillEnv, "0")
		if StillPacing() || !PreferHardwareDecode() {
			t.Fatal("explicit off must override only still pacing")
		}
	})
	if e := s.Save(Prefs{PreferHardwareDecode: true}); e != nil {
		t.Fatal(e)
	}
	if StillPacing() || !PreferHardwareDecode() {
		t.Fatal("next session ignored saved choices")
	}
	t.Setenv(StillEnv, "1")
	if !StillPacing() || !PreferHardwareDecode() {
		t.Fatal("explicit on did not override the saved opt-out")
	}
}
