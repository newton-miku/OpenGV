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
	if !a.Settings.StillPacing || !a.Settings.PreferHardwareDecode || a.MediaStillLocked || a.MediaDecodeLocked || a.OnMediaPreferences == nil {
		t.Fatal("new install should recommend both media options and allow opting out")
	}
	if _, e := os.Stat(s.Path); !os.IsNotExist(e) {
		t.Fatal("main window wrote defaults")
	}
	a = bind(func(k string) (string, bool) { return "0", k == mediapref.StillEnv })
	if a.Settings.StillPacing || !a.MediaStillLocked || !a.Settings.PreferHardwareDecode || a.MediaDecodeLocked {
		t.Fatal("still pacing override should lock only that option")
	}
	if e := a.OnMediaPreferences(false, false); e != nil {
		t.Fatal(e)
	}
	a = bind(noEnv)
	if !a.Settings.StillPacing || a.Settings.PreferHardwareDecode {
		t.Fatal("changing decode under an override lost the underlying pacing recommendation")
	}
	if e := a.OnMediaPreferences(false, false); e != nil {
		t.Fatal(e)
	}
	a = bind(noEnv)
	if a.Settings.StillPacing || a.Settings.PreferHardwareDecode {
		t.Fatal("user opt-out ignored on launch")
	}
	a = bind(func(k string) (string, bool) { return "1", k == mediapref.DecodeEnv })
	if a.Settings.StillPacing || a.MediaStillLocked || !a.Settings.PreferHardwareDecode || !a.MediaDecodeLocked {
		t.Fatal("decode override should lock only that option")
	}
	if e := a.OnMediaPreferences(true, true); e != nil {
		t.Fatal(e)
	}
	if saved, e := s.Read(); e != nil || !saved.StillPacing || saved.PreferHardwareDecode {
		t.Fatal("launch override leaked to disk", saved, e)
	}
}

func TestIncompleteMediaPreferencesStayReadOnlyWithOverride(t *testing.T) {
	s := mediapref.Store{Path: filepath.Join(t.TempDir(), "media.json")}
	const incomplete = `{"version":1,"prefer_hardware_decode":true}`
	if e := os.WriteFile(s.Path, []byte(incomplete), 0600); e != nil {
		t.Fatal(e)
	}
	a := new(desktopui.App)
	bindLocalMediaChoices(a, recommendedMediaStore{s}, func(k string) (string, bool) { return "1", k == mediapref.StillEnv })
	if !a.Settings.StillPacing || a.Settings.PreferHardwareDecode || !a.MediaStillLocked || !a.MediaDecodeLocked || a.OnMediaPreferences != nil {
		t.Fatal("incomplete preferences should honor only explicit overrides and stay read-only")
	}
	if b, e := os.ReadFile(s.Path); e != nil || string(b) != incomplete {
		t.Fatal("incomplete preferences rewritten", e)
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
