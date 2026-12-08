package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"opengv/internal/keymap"
)

// keymapConfigPath keeps the mapping with the other per-user OpenGV settings.
// It is a local preference: the host never sees the file and never needs it.
func keymapConfigPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "OpenGV", "keymap.json"), nil
}

type keymapFile struct {
	Rules []string `json:"rules"`
}

// LoadKeymap returns the saved mapping. A missing file means no mapping at all,
// which is the normal state: the feature stays silent until someone uses it.
func LoadKeymap() (keymap.Table, error) {
	path, err := keymapConfigPath()
	if err != nil {
		return keymap.Table{}, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return keymap.Table{}, nil
	}
	if err != nil {
		return keymap.Table{}, err
	}
	var file keymapFile
	if err := json.Unmarshal(data, &file); err != nil {
		return keymap.Table{}, err
	}
	return keymap.Parse(file.Rules)
}

// SaveKeymapRules validates before it writes: a file that cannot parse would be
// silently ignored on the next start, which looks like the mapping was lost.
func SaveKeymapRules(lines []string) error {
	table, err := keymap.Parse(lines)
	if err != nil {
		return err
	}
	path, err := keymapConfigPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(keymapFile{Rules: table.Lines()}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}
