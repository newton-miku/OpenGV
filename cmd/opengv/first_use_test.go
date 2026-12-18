package main

import (
	"os"
	"path/filepath"
	"testing"

	"opengv/internal/accountsession"
	"opengv/internal/desktopui"
	"opengv/internal/mediapref"
)

func firstUseFixtureFile(t *testing.T, name, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestFirstUseKnownLegacyMarkers(t *testing.T) {
	const origin = "https://example.test"
	guest, err := accountsession.GuestIdentityFilename(origin)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"media-preferences.json", "stream-quality.json", "account-installation.v1",
		"announcement-reads.v1.json", "device.json", "settings.json", "device-id", "device-id.json",
		filepath.Join("guest-identity", guest),
	} {
		t.Run(filepath.Base(name), func(t *testing.T) {
			dir := t.TempDir()
			// Not valid JSON or encrypted data: detection uses only file metadata.
			firstUseFixtureFile(t, filepath.Join(dir, name), "synthetic prior-use marker")
			if old, err := firstUseHasLegacyMarker(dir, "https://EXAMPLE.test:443/"); err != nil || !old {
				t.Fatalf("missing marker %q: old=%v err=%v", name, old, err)
			}
		})
	}
	dir := t.TempDir()
	for _, name := range []string{"mygo-main.v1.lock", ".first-use-probe.tmp", "stream-quality.json.tmp", "other/settings.json", "media-preferences.json/child", "guest-identity/other.bin"} {
		firstUseFixtureFile(t, filepath.Join(dir, name), "irrelevant fixture")
	}
	firstUseFixtureFile(t, filepath.Join(dir, "device-id"), "")
	firstUseFixtureFile(t, filepath.Join(dir, "guest-identity", guest), "other service")
	for _, other := range []string{"", "invalid", "https://other.example.test"} {
		if old, err := firstUseHasLegacyMarker(dir, other); err != nil || old {
			t.Fatalf("unrelated artifacts, directory, empty file or other service counted for %q: %v, %v", other, old, err)
		}
	}
}

// Redirect all os.UserConfigDir variants, then assert containment before any
// fixture I/O or binding. Never open a normal user profile or call client main.
func firstUseFixtureStore(t *testing.T) (mediapref.FirstUseStore, string) {
	t.Helper()
	root := t.TempDir()
	for _, key := range []string{"APPDATA", "XDG_CONFIG_HOME", "HOME"} {
		t.Setenv(key, root)
	}
	s, err := mediapref.LocalFirstUseStore()
	if err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(root, s.Path)
	if err != nil || !filepath.IsLocal(rel) || filepath.Base(s.Path) != "first-use.json" {
		t.Fatalf("tutorial store escaped fixture: %q, %v", rel, err)
	}
	return s, filepath.Dir(s.Path)
}

func firstUseBoundWindow(t *testing.T) (*desktopui.App, *controllerWindow) {
	a := &desktopui.App{}
	attachFirstUse(a)
	return a, newControllerWindow(t, a.View, 920, 680)
}

func TestFirstUseBoundWindowProgressOverRestart(t *testing.T) {
	s, dir := firstUseFixtureStore(t)
	unlock, err := acquireMainInstanceIn(dir) // normal startup creates the lock first
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	recorded := func(want mediapref.FirstUseState) {
		t.Helper()
		got, err := s.Begin(func() (bool, error) { t.Fatal("binding failed to persist first use"); return false, nil })
		if err != nil || got != want {
			t.Fatalf("persisted %+v, %v; want %+v", got, err, want)
		}
	}
	click := func(w *controllerWindow, label string) {
		t.Helper()
		if err := w.Click(label); err != nil {
			t.Fatal(err)
		}
		w.Frame()
	}
	_, w := firstUseBoundWindow(t)
	if !w.HasText("跳过教学") {
		t.Fatal("the instance lock was mistaken for an old installation")
	}
	recorded(mediapref.FirstUseState{})
	// Simulate unrelated startup provisioning after the early guide snapshot.
	firstUseFixtureFile(t, filepath.Join(dir, "device-id.json"), "synthetic later marker")
	_, w = firstUseBoundWindow(t)
	click(w, "下一步")
	recorded(mediapref.FirstUseState{Step: 1})
	_, w = firstUseBoundWindow(t)
	if !w.HasText("使用引导  2 / 3") {
		t.Fatal("binding did not restore the saved page")
	}
	click(w, "跳过教学")
	done := mediapref.FirstUseState{Step: 1, Dismissed: true, QualityTipSeen: true}
	recorded(done)
	a, w := firstUseBoundWindow(t)
	if w.HasText("跳过教学") {
		t.Fatal("dismissed guide reopened on launch")
	}
	a.ReplayFirstUseGuide()
	w.publish()
	click(w, "下一步")
	click(w, "跳过教学")
	recorded(done)
	_, w = firstUseBoundWindow(t)
	if w.HasText("跳过教学") {
		t.Fatal("deliberate replay rearmed the automatic guide")
	}
}

func TestFirstUseBoundWindowMigratesWithoutChangingPreferences(t *testing.T) {
	s, dir := firstUseFixtureStore(t)
	pref := filepath.Join(dir, "stream-quality.json")
	const synthetic = "synthetic preference: leave unchanged"
	firstUseFixtureFile(t, pref, synthetic)
	before, err := os.Stat(pref)
	if err != nil {
		t.Fatal(err)
	}
	a, w := firstUseBoundWindow(t)
	a.FirstUseAdvancedChanged(true)
	if w.HasText("跳过教学") {
		t.Fatal("returning user unexpectedly received the automatic guide")
	}
	want := mediapref.FirstUseState{Dismissed: true, QualityTipSeen: true}
	if got, err := s.Begin(nil); err != nil || got != want {
		t.Fatalf("returning profile not quietly migrated: %+v, %v", got, err)
	}
	after, err := os.Stat(pref)
	if err != nil || !os.SameFile(before, after) || !after.ModTime().Equal(before.ModTime()) {
		t.Fatalf("preference metadata changed: %v", err)
	}
	if raw, err := os.ReadFile(pref); err != nil || string(raw) != synthetic {
		t.Fatalf("synthetic preference changed: %v", err)
	}
}
