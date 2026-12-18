package main

import (
	"os"
	"path/filepath"
	"testing"

	"opengv/internal/desktopui"
	"opengv/internal/mediapref"
)

// Exercise the real first-use binding with a private profile and the actual MyGo
// widget tree. No account, peer, display capture or network is opened.
func openJourneyFixture(t *testing.T) (*desktopui.App, *controllerWindow) {
	t.Helper()
	a := new(desktopui.App)
	a.Settings = desktopui.Settings{Quality: 1, Fps: 60}
	bad := func(string, string) error { t.Fatal("tutorial started a remote session"); return nil }
	a.OnConnect, a.OnWatch = bad, bad
	a.OnSetAssistance = func(bool) { t.Fatal("tutorial altered inbound assistance") }
	attachFirstUse(a)
	s, e := mediapref.LocalStreamQualityStore()
	if e != nil {
		t.Fatal(e)
	}
	bindStreamQualityChoices(a, s)
	w := newControllerWindow(t, a.View, 920, 680)
	w.Frame()
	return a, w
}

func journeyClick(t *testing.T, w *controllerWindow, label string) {
	t.Helper()
	if e := w.Click(label); e != nil {
		t.Fatal(label, e)
	}
	w.Frame()
}

func TestNewcomerJourneyPersistsSkipAndLeavesRemoteUntouched(t *testing.T) {
	root := t.TempDir()
	t.Setenv("APPDATA", root)
	t.Setenv("XDG_CONFIG_HOME", root)
	_, w := openJourneyFixture(t)
	if !w.HasText("跳过教学") || !w.HasText("伙伴的设备ID") {
		t.Fatal("setup blocked the ordinary home or missed the welcome card")
	}
	journeyClick(t, w, "下一步")
	_, w = openJourneyFixture(t)
	if !w.HasText("使用引导  2 / 3") {
		t.Fatal("first-use progress did not survive restart")
	}
	journeyClick(t, w, "跳过教学")
	a, w := openJourneyFixture(t)
	if w.HasText("跳过教学") || !w.HasText("伙伴的设备ID") {
		t.Fatal("skipped tutorial returned or disabled the home")
	}
	if _, auto, manual := mediapref.SessionStreamQuality(); !auto || manual {
		t.Fatal("tutorial silently wrote quality choices")
	}
	a.ReplayFirstUseGuide()
	w.publish()
	if !w.HasText("使用引导  1 / 3") {
		t.Fatal("opt-in replay missing")
	}
	_, w = openJourneyFixture(t)
	if w.HasText("跳过教学") {
		t.Fatal("replay rearmed the tutorial on next launch")
	}
	if _, e := os.Stat(filepath.Join(root, "OpenGV", "media-preferences.json")); !os.IsNotExist(e) {
		t.Fatal("the walkthrough saved expert media switches", e)
	}
}

func TestUpgradedJourneyPreservesManualProfileAndOffersExplicitReplay(t *testing.T) {
	root := t.TempDir()
	t.Setenv("APPDATA", root)
	t.Setenv("XDG_CONFIG_HOME", root)
	s, e := mediapref.LocalStreamQualityStore()
	if e != nil {
		t.Fatal(e)
	}
	want := mediapref.StreamQuality{Kbps: 22500, FPS: 144}
	if e = s.Save(want); e != nil {
		t.Fatal(e)
	}
	before, e := os.ReadFile(s.Path)
	if e != nil {
		t.Fatal(e)
	}
	a, w := openJourneyFixture(t)
	if w.HasText("跳过教学") || a.Settings.QualityKbps != want.Kbps || a.Settings.Fps != int(want.FPS) {
		t.Fatal("upgrade reset manual profile or reopened welcome")
	}
	a.ReplayFirstUseGuide()
	w.publish()
	journeyClick(t, w, "下一步")
	journeyClick(t, w, "下一步")
	journeyClick(t, w, "完成教学")
	_, w = openJourneyFixture(t)
	if w.HasText("跳过教学") {
		t.Fatal("replay erased old-user status")
	}
	after, e := os.ReadFile(s.Path)
	if e != nil || string(before) != string(after) {
		t.Fatal("tutorial touched an explicit quality choice")
	}
}

// A returning user can undo an explicit profile on the visible basic page.
// Merely opening Advanced, returning to Basic or replaying help never saves.
func TestJourneyAdvancedDraftThenExplicitRestore(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	s, err := mediapref.LocalStreamQualityStore()
	if err != nil {
		t.Fatal(err)
	}
	saved := mediapref.StreamQuality{Kbps: 22500, FPS: 144}
	if err := s.Save(saved); err != nil {
		t.Fatal(err)
	}
	a, w := openJourneyFixture(t)
	a.ShowSettings()
	w.publish()
	if !w.HasText("手动设置") || w.HasText("应用画质偏好") {
		t.Fatal("basic page shows editor or fails to reflect saved manual choice")
	}
	journeyClick(t, w, "查看高级设置")
	if !w.HasText("手动画质") || !w.HasText("应用画质偏好") {
		t.Fatal("manual choices missing after explicit navigation")
	}
	journeyClick(t, w, "常规")
	q, pres, e := s.Read()
	if e != nil || !pres || q != saved {
		t.Fatalf("advanced visit changed the disk record: %+v,%t,%v", q, pres, e)
	}
	journeyClick(t, w, "恢复自动推荐")
	if !w.HasText("自动推荐") {
		t.Fatal("saved mode not reset on basic page")
	}
	if _, auto, manual := mediapref.SessionStreamQuality(); !auto || manual {
		t.Fatal("restore action left a manual quality record")
	}
	if _, err = os.Stat(s.Path); !os.IsNotExist(err) {
		t.Fatalf("explicit restore should clear the override: %v", err)
	}
	a, w = openJourneyFixture(t)
	if w.HasText("跳过教学") {
		t.Fatal("quality reset restarted the tutorial")
	}
	a.ShowSettings()
	w.publish()
	journeyClick(t, w, "重新查看使用引导")
	if !w.HasText("跳过教学") {
		t.Fatal("returning users have no replay from real settings")
	}
}
