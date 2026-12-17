package mediapref

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// UpdateStore records the choice separately from media and account data.
// Absent means the default for an official build. An unreadable or unknown
// preference disables background checks and is never overwritten.
type UpdateStore struct{ Path string }

func LocalUpdateStore() UpdateStore {
	store, err := LocalStore()
	if err != nil {
		return UpdateStore{}
	}
	return UpdateStore{Path: filepath.Join(filepath.Dir(store.Path), "software-updates.json")}
}

func (s UpdateStore) Read() (bool, error) {
	if s.Path == "" {
		return false, os.ErrInvalid
	}
	info, err := os.Lstat(s.Path)
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxSize {
		return false, os.ErrInvalid
	}
	b, err := os.ReadFile(s.Path)
	if err != nil {
		return false, err
	}
	switch strings.Trim(string(b), " \t\r\n") {
	case "true":
		return true, nil
	case "false":
		return false, nil
	}
	return false, os.ErrInvalid
}

func (s UpdateStore) Save(on bool) error {
	if _, err := s.Read(); err != nil {
		return err
	}
	return writePreferenceJSON(s.Path, ".updates-*.tmp", on)
}
