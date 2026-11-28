package main

import (
	"os"
	"path/filepath"
	"testing"

	"opengv/internal/desktopui"
	"opengv/internal/mediapref"
)

func TestMainStreamQualityExplicitSaveReloadAndFailure(t *testing.T) {
	s := mediapref.StreamQualityStore{Path: filepath.Join(t.TempDir(), "stream-quality.json")}
	a := &desktopui.App{}
	bindStreamQualityChoices(a, s)
	if _, ok, err := s.Read(); ok || err != nil {
		t.Fatal("binding created a preference", err)
	}
	if err := a.OnStreamQuality(12345, 90); err != nil {
		t.Fatal(err)
	}
	b := &desktopui.App{}
	bindStreamQualityChoices(b, s)
	q, ok, err := s.Read()
	if !ok || err != nil || q.Kbps != 12345 || q.FPS != 90 || b.Settings.QualityKbps != 12345 {
		t.Fatalf("reload: q=%v settings=%+v err=%v", q, b.Settings, err)
	}
	if err := b.OnStreamQuality(999, 144); err == nil {
		t.Fatal("out-of-range input saved")
	}
	if err := b.OnFollowHostQuality(); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.Read(); ok || err != nil {
		t.Fatal("reset failed", err)
	}
	if err := os.WriteFile(s.Path, []byte(`{"version":2}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := b.OnStreamQuality(15000, 144); err == nil {
		t.Fatal("save claimed success over future schema")
	}
	if err := b.OnFollowHostQuality(); err == nil {
		t.Fatal("reset claimed success over future schema")
	}
	data, e := os.ReadFile(s.Path)
	if e != nil || string(data) != `{"version":2}` {
		t.Fatal("future schema was modified")
	}
}
