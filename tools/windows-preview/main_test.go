package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPreviewFlags(t *testing.T) {
	values := []string{"main.accountServerURL=https://example.org"}
	for _, version := range []string{"", "v0.4.6-beta3 -X main.other=1", "v0.4.6 beta3"} {
		if _, err := previewFlags(values, version, true); err == nil {
			t.Fatal("accepted invalid version for official updates")
		}
	}
	plain, err := previewFlags(values, "", false)
	if err != nil || strings.Contains(plain, "updateSource") || strings.Contains(plain, "main.version") {
		t.Fatal("custom deployment opted into official updates by default")
	}
	ld, err := previewFlags(values, "v0.4.6-beta3", true)
	if err != nil || !strings.HasSuffix(ld, " -X main.version=v0.4.6-beta3 -X main.updateSource=github") {
		t.Fatal("missing version or updater")
	}
}

func TestPreviewEndpoints(t *testing.T) {
	const a, v, s = "https://accounts.example.org", "https://viewer.example.org/", "wss://signal.example.org/v1/host"
	for _, tc := range []struct {
		a, v, s string
		count   int
	}{
		{a + "/", "", "", 1}, {a, v, s, 3}, {"", v, s, 0}, {a, "", s, 0}, {a, v, "", 0},
		{a + "/extra", v, s, 0}, {a + " -X main.other=1", v, s, 0},
		{"http://localhost", v, s, 0}, {"https://user@example.org", v, s, 0},
		{a, v + "?extra", s, 0}, {a, v, s + "/", 0}, {a, v, "ws://signal.example.org/v1/host", 0},
	} {
		_, values, err := endpoints(tc.a, tc.v, tc.s)
		if len(values) != tc.count || (err != nil) != (tc.count == 0) {
			t.Fatal(tc, err)
		}
		if tc.count > 0 && values[0] != "main.accountServerURL="+a {
			t.Fatal("unexpected origin")
		}
	}
}

func TestProfileIsolation(t *testing.T) {
	t.Setenv("OGV_VIEWER_BASE", "https://viewer.example.org/")
	path := filepath.Join(t.TempDir(), "profile.json")
	for _, text := range []string{`{"accountURL":"https://example.org","extra":true}`, `null`, `{}`, `{}{}`, `[1]`} {
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := readProfile(path); err == nil {
			t.Fatal("accepted invalid profile")
		}
	}
	if err := os.WriteFile(path, []byte(`{"accountURL":"https://example.org"}`), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := readProfile(path)
	if err != nil || p.Viewer != "" || p.Account != "https://example.org" {
		t.Fatal("mixed file and environment")
	}
}
