package mediapref

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAutoMediaDoesNotTreatExplicitOffAsMissing(t *testing.T) {
	s := Store{Path: filepath.Join(t.TempDir(), "media.json")}
	if got, e := s.ReadRecommended(); e != nil || got != (Prefs{StillPacing: true, PreferHardwareDecode: true}) {
		t.Fatalf("missing: %+v %v", got, e)
	}
	if _, e := os.Stat(s.Path); !os.IsNotExist(e) {
		t.Fatal("read created state", e)
	}
	if e := s.Save(Prefs{}); e != nil {
		t.Fatal(e)
	}
	if got, e := s.ReadRecommended(); e != nil || got != (Prefs{}) {
		t.Fatal("saved opt-out lost", got, e)
	}
	if e := os.WriteFile(s.Path, []byte(`{"version":5}`), 0600); e != nil {
		t.Fatal(e)
	}
	if got, e := s.ReadRecommended(); e == nil || got != (Prefs{}) {
		t.Fatal("future record silently enabled a preview", got, e)
	}
}

func TestAutomaticSessionPreferenceSeparatesAbsentManualAndUnreadable(t *testing.T) {
	root := t.TempDir()
	t.Setenv("APPDATA", root)
	t.Setenv("XDG_CONFIG_HOME", root)
	s, e := LocalStreamQualityStore()
	if e != nil {
		t.Fatal(e)
	}
	check := func(want StreamQuality, auto, manual bool) {
		t.Helper()
		q, a, m := SessionStreamQuality()
		if q != want || a != auto || m != manual {
			t.Fatalf("q=%+v auto=%t manual=%t; want %+v %t %t", q, a, m, want, auto, manual)
		}
	}
	check(StreamQuality{}, true, false)
	if _, e := os.Stat(filepath.Dir(s.Path)); !os.IsNotExist(e) {
		t.Fatal("selection wrote novice configuration", e)
	}
	want := StreamQuality{Kbps: 22500, FPS: 144}
	if e := s.Save(want); e != nil {
		t.Fatal(e)
	}
	check(want, false, true)
	if e := s.Clear(); e != nil {
		t.Fatal(e)
	}
	check(StreamQuality{}, true, false)
	future := `{"version":2,"fps":90,"kbps":12000}`
	if e := os.WriteFile(s.Path, []byte(future), 0600); e != nil {
		t.Fatal(e)
	}
	check(StreamQuality{}, false, false)
	if b, e := os.ReadFile(s.Path); e != nil || string(b) != future {
		t.Fatal("future data touched", e)
	}
}
