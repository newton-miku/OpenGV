package mediapref

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sessionOverlayTestPath(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("APPDATA", root)
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("HOME", root)
	dir, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	if rel, err := filepath.Rel(root, dir); err != nil || !filepath.IsLocal(rel) {
		t.Fatal("config directory escaped the test profile")
	}
	return filepath.Join(dir, "OpenGV", "session-overlay.json")
}

func TestSessionStatsVisibleRoundTrip(t *testing.T) {
	path := sessionOverlayTestPath(t)
	dir := filepath.Dir(path)
	if !SessionStatsVisible() {
		t.Fatal("network stats should be visible on first use")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("reading the default created state: %v", err)
	}
	for _, want := range []bool{false, true} {
		if err := SaveSessionStatsVisible(want); err != nil {
			t.Fatal(err)
		}
		if got := SessionStatsVisible(); got != want {
			t.Fatalf("next session: got %t, want %t", got, want)
		}
		raw, err := os.ReadFile(path)
		if err != nil || strings.TrimSpace(string(raw)) != fmt.Sprintf(`{"version":1,"stats_visible":%t}`, want) {
			t.Fatalf("unexpected overlay record: %q, %v", raw, err)
		}
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatalf("unexpected files after saving: %v, %v", entries, err)
	}
}

func TestSessionStatsVisibleIndependentOfMediaPreferences(t *testing.T) {
	path := sessionOverlayTestPath(t)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	media := filepath.Join(dir, "media-preferences.json")
	const future = `{"version":99}`
	const hidden = `{ "stats_visible": false, "version": 1 }`
	if err := os.WriteFile(media, []byte(future), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(hidden), 0600); err != nil {
		t.Fatal(err)
	}
	if SessionStatsVisible() {
		t.Fatal("ignored saved opt-out")
	}
	if err := SaveSessionStatsVisible(false); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != hidden {
		t.Fatalf("unchanged choice rewrote the record: %q, %v", raw, err)
	}
	if err := SaveSessionStatsVisible(true); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(media); err != nil || string(raw) != future {
		t.Fatalf("overlay save changed media preferences: %q, %v", raw, err)
	}
}

func TestSessionStatsVisiblePreservesInvalidRecords(t *testing.T) {
	path := sessionOverlayTestPath(t)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	const valid = `{"version":1,"stats_visible":false}`
	for _, tc := range []struct{ name, body string }{
		{"empty", ""},
		{"truncated", `{"version":1,`},
		{"null", `null`},
		{"missing version", `{"stats_visible":false}`},
		{"future", `{"version":2,"stats_visible":false}`},
		{"missing choice", `{"version":1}`},
		{"null choice", `{"version":1,"stats_visible":null}`},
		{"wrong type", `{"version":1,"stats_visible":"false"}`},
		{"unknown field", `{"version":1,"stats_visible":false,"extra":0}`},
		{"wrong case", `{"version":1,"Stats_Visible":false}`},
		{"duplicate", `{"version":2,"version":1,"stats_visible":false}`},
		{"trailing data", valid + " {}"},
		{"oversize", valid + strings.Repeat(" ", maxSize+1-len(valid))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(tc.body), 0600); err != nil {
				t.Fatal(err)
			}
			if !SessionStatsVisible() {
				t.Fatal("invalid record hid stats")
			}
			for _, visible := range []bool{true, false} {
				if err := SaveSessionStatsVisible(visible); err == nil {
					t.Fatalf("accepted save(%t) over invalid record", visible)
				}
			}
			if raw, err := os.ReadFile(path); err != nil || string(raw) != tc.body {
				t.Fatalf("invalid record changed: %v", err)
			}
		})
	}
}

func TestSessionStatsVisibleUnavailablePaths(t *testing.T) {
	path := sessionOverlayTestPath(t)
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	if !SessionStatsVisible() || SaveSessionStatsVisible(false) == nil {
		t.Fatal("accepted a directory as an overlay record")
	}

	t.Setenv("APPDATA", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "")
	if _, err := os.UserConfigDir(); err == nil {
		t.Fatal("expected an unavailable config directory")
	}
	if !SessionStatsVisible() || SaveSessionStatsVisible(false) == nil {
		t.Fatal("unavailable profile did not fail safely")
	}
}
