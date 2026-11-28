package main

import (
	"os"
	"path/filepath"
	"testing"

	"opengv/internal/desktopui"
	"opengv/internal/mediapref"
)

func TestBeginnerMediaSetupHonorsExplicitOptOutAndEnvironment(t *testing.T) {
	s := mediapref.Store{Path: filepath.Join(t.TempDir(), "media.json")}
	bind := func(lookup func(string) (string, bool)) *desktopui.App {
		a := new(desktopui.App)
		bindLocalMediaChoices(a, recommendedMediaStore{s}, lookup)
		return a
	}
	noEnv := func(string) (string, bool) { return "", false }
	a := bind(noEnv)
	if !a.Settings.PreferHardwareDecode || a.Settings.StillPacing || a.MediaDecodeLocked {
		t.Fatal("new install should try HW decode but not enable experimental pacing")
	}
	if _, e := os.Stat(s.Path); !os.IsNotExist(e) {
		t.Fatal("main window wrote defaults")
	}
	if e := a.OnMediaPreferences(false, false); e != nil {
		t.Fatal(e)
	}
	if bind(noEnv).Settings.PreferHardwareDecode {
		t.Fatal("user opt-out ignored on launch")
	}
	a = bind(func(k string) (string, bool) { return "1", k == mediapref.DecodeEnv })
	if !a.Settings.PreferHardwareDecode || !a.MediaDecodeLocked {
		t.Fatal("override lost")
	}
	if e := a.OnMediaPreferences(true, true); e != nil {
		t.Fatal(e)
	}
	if saved, e := s.Read(); e != nil || !saved.StillPacing || saved.PreferHardwareDecode {
		t.Fatal("launch override leaked to disk", saved, e)
	}
}

func TestUnreadableStreamQualityNeverClaimsAutomaticOrWrites(t *testing.T) {
	s := mediapref.StreamQualityStore{Path: filepath.Join(t.TempDir(), "quality.json")}
	future := `{"version":87,"fps":144,"kbps":30000}`
	if e := os.WriteFile(s.Path, []byte(future), 0600); e != nil {
		t.Fatal(e)
	}
	a := new(desktopui.App)
	bindStreamQualityChoices(a, s)
	if !a.StreamQualityUnavailable || a.OnStreamQuality != nil || a.OnFollowHostQuality != nil {
		t.Fatal("invalid record presented as editable automatic")
	}
	if b, e := os.ReadFile(s.Path); e != nil || string(b) != future {
		t.Fatal("invalid settings rewritten")
	}
}
