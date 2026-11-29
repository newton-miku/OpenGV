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

type keyboardRecordV2 struct {
	Version   int                 `json:"version"`
	Shortcuts shortcut.Bindings   `json:"shortcuts"`
	KeyEcho   *bool               `json:"key_echo"`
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
	
	if len(data) == 0 {
		return off, nil
	}
	
	// Try v2 format first
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	var v2 keyboardRecordV2
	if err := d.Decode(&v2); err == nil {
		if err := d.Decode(new(json.RawMessage)); err == io.EOF {
			if v2.Version == 2 {
				if err := v2.Shortcuts.Validate(); err != nil {
					return off, errors.New("键盘设置格式或版本未识别")
				}
				echo := false
				if v2.KeyEcho != nil {
					echo = *v2.KeyEcho
				}
				return KeyboardPreferences{Shortcuts: v2.Shortcuts, KeyEcho: echo}, nil
			}
		}
	}
	
	// Try v1 migration
	d = json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	var v1 keyboardRecordV1
	if err := d.Decode(&v1); err == nil {
		if err := d.Decode(new(json.RawMessage)); err == io.EOF {
			if v1.Version == 1 {
				// Migrate v1: SafeDisconnect bool -> Disconnect chord
				bindings := shortcut.Defaults()
				if v1.SafeDisconnect != nil && *v1.SafeDisconnect {
					bindings.Disconnect = "Ctrl+Shift+Q"
				}
				echo := false
				if v1.KeyEcho != nil {
					echo = *v1.KeyEcho
				}
				return KeyboardPreferences{Shortcuts: bindings, KeyEcho: echo}, nil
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
	return writePreferenceJSON(s.Path, ".keyboard-preferences-*.tmp", keyboardRecordV2{
		Version:   2,
		Shortcuts: v.Shortcuts,
		KeyEcho:   &v.KeyEcho,
	})
}
