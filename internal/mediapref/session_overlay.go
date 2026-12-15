package mediapref

import (
	"encoding/json/v2"
	"errors"
	"io"
	"os"
	"path/filepath"
)

const sessionOverlayVersion = 1

var errSessionOverlayFormat = errors.New("网络状态显示设置格式或版本未识别")

type sessionOverlayRecord struct {
	Version      int   `json:"version"`
	StatsVisible *bool `json:"stats_visible"`
}

func sessionOverlayPath() (string, error) {
	media, err := LocalStore()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(media.Path), "session-overlay.json"), nil
}

// Only a missing file returns (nil, nil). A missing or null field is damage,
// not an explicit choice to hide the overlay.
func readSessionStatsVisible(path string) (*bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxSize {
		return nil, errSessionOverlayFormat
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(info, opened) {
		return nil, errSessionOverlayFormat
	}
	data, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil {
		return nil, err
	}
	var rec sessionOverlayRecord
	if len(data) > maxSize || json.Unmarshal(data, &rec, json.RejectUnknownMembers(true)) != nil ||
		rec.Version != sessionOverlayVersion || rec.StatsVisible == nil {
		return nil, errSessionOverlayFormat
	}
	return rec.StatsVisible, nil
}

// SessionStatsVisible defaults to showing network stats unless explicitly hidden.
func SessionStatsVisible() bool {
	path, err := sessionOverlayPath()
	if err != nil {
		return true
	}
	visible, err := readSessionStatsVisible(path)
	return err != nil || visible == nil || *visible
}

// SaveSessionStatsVisible never replaces an unreadable or unrecognized record.
func SaveSessionStatsVisible(visible bool) error {
	path, err := sessionOverlayPath()
	if err != nil {
		return err
	}
	current, err := readSessionStatsVisible(path)
	if err != nil {
		return err
	}
	if current != nil && *current == visible {
		return nil
	}
	return writePreferenceJSON(path, ".session-overlay-*.tmp", sessionOverlayRecord{
		Version: sessionOverlayVersion, StatsVisible: &visible,
	})
}
