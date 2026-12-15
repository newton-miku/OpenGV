package mediapref

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStreamQualityRequiresExplicitValidSelection(t *testing.T) {
	root := t.TempDir()
	t.Setenv("APPDATA", root)
	t.Setenv("XDG_CONFIG_HOME", root)
	s, err := LocalStreamQualityStore()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.Read(); ok || err != nil {
		t.Fatal("missing preference was applied", err)
	}
	if _, _, ok := SavedStreamQuality(); ok {
		t.Fatal("implicit default pushed to peer")
	}
	if err := s.Clear(); err != nil {
		t.Fatal(err)
	}
	if _, e := os.Stat(filepath.Dir(s.Path)); !errors.Is(e, os.ErrNotExist) {
		t.Fatalf("read touched disk: %v", e)
	}
	for _, q := range []StreamQuality{{1000, 30}, {12500, 60}, {23125, 90}, {200000, 144}, {60000, 120}, {69300, 165}, {80000, 240}} {
		if err := s.Save(q); err != nil {
			t.Fatal(err)
		}
		k, f, ok := SavedStreamQuality()
		if !ok || k != q.Kbps || f != q.FPS {
			t.Fatalf("lost %v => %d/%d", q, k, f)
		}
	}
	for _, bad := range []StreamQuality{{-1, 60}, {999, 60}, {200001, 90}, {5000, 0}, {5000, 59}, {5000, 121}, {5000, 166}, {5000, 241}} {
		if s.Save(bad) == nil {
			t.Fatalf("accepted %v", bad)
		}
	}
	got, ok, err := s.Read()
	if !ok || err != nil || got != (StreamQuality{80000, 240}) {
		t.Fatal("failed save changed last valid quality", got, err)
	}
	m, _ := LocalStore()
	if err := m.Save(Prefs{true, false}); err != nil {
		t.Fatal(err)
	}
	got, ok, err = s.Read()
	if !ok || err != nil || got.Kbps != 80000 {
		t.Fatal("preview switches rewrote quality")
	}
	if err := s.Clear(); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := SavedStreamQuality(); ok {
		t.Fatal("reset unexpectedly reapplied the previous target")
	}
	if other, e := m.Read(); e != nil || !other.StillPacing {
		t.Fatal("reset changed local media switches", other, e)
	}
}

func TestStreamQualityPreservesCorruptOrFutureRecord(t *testing.T) {
	s := StreamQualityStore{filepath.Join(t.TempDir(), "quality.json")}
	for _, raw := range []string{`{"version":2,"kbps":1000,"fps":30}`, `{"version":1,"kbps":1001,"fps":15}`, `{"version":1,"fps":60}`, `{"version":1,"kbps":12500,"fps":60,"relayMaxKbps":1}`, `{"version":1,"kbps":1000,"fps":30} {}`, strings.Repeat(" ", maxSize+1)} {
		if err := os.WriteFile(s.Path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if _, ok, err := s.Read(); ok || err == nil {
			t.Fatal("unexpected quality accepted")
		}
		if err := s.Save(StreamQuality{8000, 60}); err == nil {
			t.Fatal("overwrote incompatible record")
		}
		if err := s.Clear(); err == nil {
			t.Fatal("reset erased incompatible record")
		}
		b, e := os.ReadFile(s.Path)
		if e != nil || string(b) != raw {
			t.Fatal("original record changed")
		}
	}
}
