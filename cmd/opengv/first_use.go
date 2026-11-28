package main

import (
	"errors"
	"os"
	"path/filepath"

	"opengv/internal/accountsession"
	"opengv/internal/desktopui"
	"opengv/internal/mediapref"
)

// Called after acquiring the main-instance lock, before any guest or account
// startup work. Child windows, CLI, demo and moderation preview do not bind it.
func attachFirstUse(a *desktopui.App) {
	store, err := mediapref.LocalFirstUseStore()
	state := mediapref.FirstUseState{Dismissed: true, QualityTipSeen: true}
	if err == nil {
		state, err = store.Begin(func() (bool, error) {
			return firstUseHasLegacyMarker(filepath.Dir(store.Path), accountServerURL)
		})
	}
	a.ConfigureFirstUseGuide(state.Step, state.Dismissed, state.QualityTipSeen, func(step int, dismissed, qualityTipSeen bool) error {
		if err != nil {
			return err // Manual replay still works for this launch.
		}
		return store.Save(mediapref.FirstUseState{Step: step, Dismissed: dismissed, QualityTipSeen: qualityTipSeen})
	})
}

// Only published product filenames count, never directory contents, temporary
// probes or instance locks. Non-empty ordinary files are sufficient evidence:
// do not parse settings, open guest seeds or inspect the account/password vaults.
func firstUseHasLegacyMarker(dir, origin string) (bool, error) {
	markers := []string{
		"media-preferences.json", "stream-quality.json", // OpenGV explicit saves
		"account-installation.v1", "announcement-reads.v1.json", // enrollment / acknowledged announcements
		"device.json", "settings.json", // prior desktop sessions / GDI settings
		"device-id", "device-id.json", // earlier local device identity formats
	}
	if name, err := accountsession.GuestIdentityFilename(origin); err == nil {
		markers = append(markers, filepath.Join("guest-identity", name))
	}
	for _, name := range markers {
		info, err := os.Lstat(filepath.Join(dir, name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, err // Uncertain profile: suppress automatic prompts.
		}
		if info.Mode().IsRegular() && info.Size() > 0 {
			return true, nil
		}
	}
	return false, nil
}
