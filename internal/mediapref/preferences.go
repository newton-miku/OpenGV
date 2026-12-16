// Package mediapref stores local media preview choices, not account or session data.
package mediapref

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
)

const (
	StillEnv  = "OGV_STILL_PACING"
	DecodeEnv = "OGV_HW_DECODE"
	maxSize   = 4096
)

type Prefs struct {
	StillPacing          bool
	PreferHardwareDecode bool
}

// Selection distinguishes an effective choice from a preference on disk.
type Selection struct {
	Prefs
	StillForced, DecodeForced bool
}

func Resolve(saved Prefs, lookup func(string) (string, bool)) Selection {
	pick := func(key string, v bool) (bool, bool) {
		if raw, set := lookup(key); set {
			return raw == "1", true
		}
		return v, false
	}
	var s Selection
	s.StillPacing, s.StillForced = pick(StillEnv, saved.StillPacing)
	s.PreferHardwareDecode, s.DecodeForced = pick(DecodeEnv, saved.PreferHardwareDecode)
	return s
}

type Store struct{ Path string }

func LocalStore() (Store, error) {
	dir, err := os.UserConfigDir()
	if err != nil || dir == "" {
		return Store{}, errors.New("本机用户配置目录不可用")
	}
	return Store{Path: filepath.Join(dir, "OpenGV", "media-preferences.json")}, nil
}

type diskPrefs struct {
	Version int   `json:"version"`
	Still   *bool `json:"still_pacing"`
	Decode  *bool `json:"prefer_hardware_decode"`
}

func (s Store) Read() (Prefs, error) {
	return s.readOr(Prefs{})
}

// ReadRecommended only supplies defaults when the file is absent, never for
// missing fields or explicit opt-outs. The sender checks whether it can pace
// near-static updates; the viewer tries D3D11 with a system-memory fallback.
func (s Store) ReadRecommended() (Prefs, error) {
	return s.readOr(Prefs{StillPacing: true, PreferHardwareDecode: true})
}

func (s Store) readOr(missing Prefs) (Prefs, error) {
	if s.Path == "" {
		return Prefs{}, errors.New("本机媒体设置路径为空")
	}
	f, err := os.Open(s.Path)
	if errors.Is(err, os.ErrNotExist) {
		return missing, nil
	}
	if err != nil {
		return Prefs{}, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil {
		return Prefs{}, err
	}
	var rec diskPrefs
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if len(b) > maxSize || dec.Decode(&rec) != nil || rec.Version != 1 || rec.Still == nil || rec.Decode == nil || dec.Decode(new(json.RawMessage)) != io.EOF {
		return Prefs{}, errors.New("媒体设置格式或版本未识别")
	}
	return Prefs{StillPacing: *rec.Still, PreferHardwareDecode: *rec.Decode}, nil
}

// Only the main window writes. Stage beside the target; do not overwrite a
// future-version or malformed preference file with values from this build.
func (s Store) Save(v Prefs) error {
	if _, err := s.Read(); err != nil {
		return err
	}
	return writePreferenceJSON(s.Path, ".media-preferences-*.tmp", diskPrefs{1, &v.StillPacing, &v.PreferHardwareDecode})
}

// Stage on the same volume. A failed write leaves the last applied settings intact.
func writePreferenceJSON(path, pattern string, record any) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() { _ = tmp.Close(); _ = os.Remove(name) }()
	if err = json.NewEncoder(tmp).Encode(record); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func current() Selection {
	var saved Prefs
	if store, err := LocalStore(); err == nil {
		saved, _ = store.ReadRecommended()
	}
	return Resolve(saved, os.LookupEnv)
}

func StillPacing() bool          { return current().StillPacing }
func PreferHardwareDecode() bool { return current().PreferHardwareDecode }
