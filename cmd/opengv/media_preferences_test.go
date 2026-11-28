package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"

	"opengv/internal/desktopui"
	"opengv/internal/mediapref"
)

type inertMediaStore struct {
	saved            mediapref.Prefs
	readErr, saveErr error
	writes           int
}

func (s *inertMediaStore) Read() (mediapref.Prefs, error) { return s.saved, s.readErr }
func (s *inertMediaStore) Save(v mediapref.Prefs) error {
	if s.saveErr != nil {
		return s.saveErr
	}
	s.saved = v
	s.writes++
	return nil
}

func TestLocalMediaEnvironmentDoesNotGetSaved(t *testing.T) {
	st := &inertMediaStore{}
	a := &desktopui.App{}
	lookup := func(k string) (string, bool) { return "1", k == mediapref.StillEnv }
	bindLocalMediaChoices(a, st, lookup)
	if !a.Settings.StillPacing || !a.MediaStillLocked || a.Settings.PreferHardwareDecode || a.MediaDecodeLocked || a.MediaNote == "" || st.writes != 0 {
		t.Fatal("incorrect initial effective choices")
	}
	if a.OnMediaPreferences(false, true) == nil || st.writes != 0 {
		t.Fatal("environment override could be changed")
	}
	if err := a.OnMediaPreferences(true, true); err != nil {
		t.Fatal(err)
	}
	if !st.saved.PreferHardwareDecode || st.saved.StillPacing || st.writes != 1 {
		t.Fatalf("override leaked to disk: %+v", st.saved)
	}
	st.saveErr = errors.New("test failure")
	if a.OnMediaPreferences(true, false) == nil || !st.saved.PreferHardwareDecode || st.writes != 1 {
		t.Fatal("failed save replaced prior choice")
	}
	fresh := &desktopui.App{}
	bindLocalMediaChoices(fresh, st, func(string) (string, bool) { return "", false })
	if fresh.Settings.StillPacing || !fresh.Settings.PreferHardwareDecode {
		t.Fatal("fresh window inherited env override")
	}
}

func TestInvalidMediaConfigLeavesViewAndPermissionsAlone(t *testing.T) {
	a := &desktopui.App{}
	st := &inertMediaStore{readErr: errors.New("future version")}
	bindLocalMediaChoices(a, st, func(k string) (string, bool) { return "0", false })
	if !a.MediaDecodeLocked || !a.MediaStillLocked || a.OnMediaPreferences != nil || a.MediaNote == "" || st.writes != 0 || a.AssistDemo || a.RemoteAssistEnabled {
		t.Fatal("broken config changed admission or became writable")
	}
}

func TestLocalDisplayChecksAreExplicitAndSingleFlight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		a := &desktopui.App{}
		checks, opens := 0, 0
		callbacks := make(chan func(), 1)
		gate := make(chan struct{})
		bindDisplayCheck(a, ctx, func(fn func()) { callbacks <- fn }, func() string { checks++; <-gate; return "已枚举 2 个输出" }, func() error { opens++; return errors.New("fixture") })
		if checks != 0 || opens != 0 || a.DisplayCheck != "" {
			t.Fatal("initialising the local window caused an action")
		}
		a.OnCheckDisplays()
		a.OnCheckDisplays()
		synctest.Wait()
		if checks != 1 || opens != 0 || !strings.Contains(a.DisplayCheck, "正在") {
			t.Fatal("duplicate checks or unexpected shell action")
		}
		close(gate)
		(<-callbacks)()
		if a.DisplayCheck != "已枚举 2 个输出" {
			t.Fatal(a.DisplayCheck)
		}
		a.OnOpenDisplaySettings()
		if opens != 1 || !strings.Contains(a.DisplayCheck, "系统") {
			t.Fatal("failed shell launch not reported")
		}
		a.OnCheckDisplays()
		edit := <-callbacks
		cancel()
		before := a.DisplayCheck
		edit()
		a.OnCheckDisplays()
		a.OnOpenDisplaySettings()
		synctest.Wait()
		if a.DisplayCheck != before || checks != 2 || opens != 1 {
			t.Fatal("closed window was mutated or reopened settings")
		}
	})
}
