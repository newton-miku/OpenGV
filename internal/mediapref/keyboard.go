package mediapref

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"

	"opengv/internal/shortcut"
)

type KeyboardPreferences struct {
	Shortcuts shortcut.Bindings
	KeyEcho   bool
}
type KeyboardStore struct{ Path string }

func LocalKeyboardStore() (KeyboardStore, error) {
	media, err := LocalStore()
	if err != nil {
		return KeyboardStore{}, err
	}
	return KeyboardStore{Path: filepath.Join(filepath.Dir(media.Path), "keyboard-preferences.json")}, nil
}

// v2 and v3 share the same fields. Only a v3 record can explicitly clear
// shortcuts; older clients reject v3 and therefore refuse to overwrite it.
type keyboardShortcutRecord struct {
	Version   int               `json:"version"`
	Shortcuts shortcut.Bindings `json:"shortcuts"`
	KeyEcho   *bool             `json:"key_echo"`
}

func keyboardRecordVersion(bindings shortcut.Bindings) int {
	for a := shortcut.Action(0); a < shortcut.ActionCount; a++ {
		if bindings.Get(a) == shortcut.Unbound {
			return 3
		}
	}
	return 2 // Keep fully bound records readable by older clients.
}

type keyboardRecordV1 struct {
	Version        int   `json:"version"`
	SafeDisconnect *bool `json:"safe_disconnect"`
	KeyEcho        *bool `json:"key_echo"`
}

func (s KeyboardStore) Read() (KeyboardPreferences, error) {
	var off KeyboardPreferences
	if s.Path == "" {
		return off, errors.New("本机键盘设置路径为空")
	}
	info, err := os.Lstat(s.Path)
	if errors.Is(err, os.ErrNotExist) {
		return off, nil
	}
	if err != nil {
		return off, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxSize {
		return off, errors.New("键盘设置格式或版本未识别")
	}
	
	f, err := os.Open(s.Path)
	if err != nil {
		return off, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil {
		return off, err
	}
	
	// Only a missing file means first run. Preserve an existing, truncated record.
	if len(data) == 0 || len(data) > maxSize {
		return off, errors.New("键盘设置格式或版本未识别")
	}

	// Check the version against the contents before accepting explicit clears.
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	var record keyboardShortcutRecord
	if err := d.Decode(&record); err == nil {
		if err := d.Decode(new(json.RawMessage)); err == io.EOF {
			if record.KeyEcho != nil && record.Version == keyboardRecordVersion(record.Shortcuts) {
				if err := record.Shortcuts.Validate(); err != nil {
					return off, errors.New("键盘设置格式或版本未识别")
				}
				return KeyboardPreferences{Shortcuts: record.Shortcuts, KeyEcho: *record.KeyEcho}, nil
			}
		}
	}

	// Try v1 migration
	d = json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	var v1 keyboardRecordV1
	if err := d.Decode(&v1); err == nil {
		if err := d.Decode(new(json.RawMessage)); err == io.EOF {
			if v1.Version == 1 && v1.SafeDisconnect != nil && v1.KeyEcho != nil {
				// Migrate v1: SafeDisconnect bool -> Disconnect chord
				bindings := shortcut.Defaults()
				if *v1.SafeDisconnect {
					bindings.Disconnect = "Ctrl+Shift+Q"
				}
				return KeyboardPreferences{Shortcuts: bindings, KeyEcho: *v1.KeyEcho}, nil
			}
		}
	}
	
	return off, errors.New("键盘设置格式或版本未识别")
}

// Only the primary window writes. Preserve newer or malformed records.
func (s KeyboardStore) Save(v KeyboardPreferences) error {
	if _, err := s.Read(); err != nil {
		return err
	}
	if err := v.Shortcuts.Validate(); err != nil {
		return err
	}
	return writePreferenceJSON(s.Path, ".keyboard-preferences-*.tmp", keyboardShortcutRecord{
		Version:   keyboardRecordVersion(v.Shortcuts),
		Shortcuts: v.Shortcuts,
		KeyEcho:   &v.KeyEcho,
	})
}
