package mediapref

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
)

// FirstUseState contains UI choices only. Step is the current card (0..2);
// dismissing the home guide and seeing the settings tip are independent.
type FirstUseState struct {
	Step           int
	Dismissed      bool
	QualityTipSeen bool
}

// FirstUseStore is written only by the primary window under its existing
// instance lock. This file never modifies media preferences or identity data.
type FirstUseStore struct{ Path string }

func LocalFirstUseStore() (FirstUseStore, error) {
	media, err := LocalStore()
	if err != nil {
		return FirstUseStore{}, err
	}
	return FirstUseStore{Path: filepath.Join(filepath.Dir(media.Path), "first-use.json")}, nil
}

const firstUseVersion = 1

var errFirstUseFormat = errors.New("本机教学进度格式或版本未识别")

type firstUseRecord struct {
	Version        int   `json:"version"`
	Step           *int  `json:"step"`
	Dismissed      *bool `json:"dismissed"`
	QualityTipSeen *bool `json:"qualityTipSeen"`
}

func (s FirstUseStore) read() (FirstUseState, bool, error) {
	if s.Path == "" {
		return FirstUseState{}, false, errors.New("本机教学进度路径为空")
	}
	// Do not open links, directories or special files as a tutorial record.
	info, err := os.Lstat(s.Path)
	if errors.Is(err, os.ErrNotExist) {
		return FirstUseState{}, false, nil
	}
	if err != nil {
		return FirstUseState{}, false, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxSize {
		return FirstUseState{}, false, errFirstUseFormat
	}
	f, err := os.Open(s.Path)
	if err != nil {
		return FirstUseState{}, false, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return FirstUseState{}, false, err
	}
	if !os.SameFile(info, opened) {
		return FirstUseState{}, false, errFirstUseFormat
	}
	b, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil {
		return FirstUseState{}, false, err
	}
	var r firstUseRecord
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if len(b) > maxSize || d.Decode(&r) != nil || d.Decode(new(json.RawMessage)) != io.EOF ||
		r.Version != firstUseVersion || r.Step == nil || *r.Step < 0 || *r.Step > 2 || r.Dismissed == nil || r.QualityTipSeen == nil {
		return FirstUseState{}, false, errFirstUseFormat
	}
	return FirstUseState{Step: *r.Step, Dismissed: *r.Dismissed, QualityTipSeen: *r.QualityTipSeen}, true, nil
}

func (s FirstUseStore) write(v FirstUseState) error {
	return writePreferenceJSON(s.Path, ".first-use-*.tmp", firstUseRecord{
		Version: firstUseVersion, Step: &v.Step, Dismissed: &v.Dismissed, QualityTipSeen: &v.QualityTipSeen,
	})
}

// Begin loads an existing guide without probing any other files. On first
// launch, the caller checks known product markers before other startup code
// creates them. Commit that decision now, even if no card is clicked this run.
// An uncertain or unwritable state suppresses automatic hints, not manual help.
func (s FirstUseStore) Begin(priorUse func() (bool, error)) (FirstUseState, error) {
	quiet := FirstUseState{Dismissed: true, QualityTipSeen: true}
	v, found, err := s.read()
	if err != nil {
		return quiet, err
	}
	if found {
		return v, nil
	}
	if priorUse != nil {
		old, err := priorUse()
		if err != nil {
			return quiet, err
		}
		if old {
			v = quiet
		}
	}
	if err := s.write(v); err != nil {
		return quiet, err
	}
	return v, nil
}

// Save preserves both one-way acknowledgements. Manually replaying a closed
// guide does not change its saved page or open it again on the next launch.
func (s FirstUseStore) Save(next FirstUseState) error {
	if next.Step < 0 || next.Step > 2 {
		return errFirstUseFormat
	}
	prev, found, err := s.read()
	if err != nil {
		return err
	}
	if prev.Dismissed {
		next.Dismissed = true
		next.Step = prev.Step
	}
	next.QualityTipSeen = next.QualityTipSeen || prev.QualityTipSeen
	if found && prev == next {
		return nil
	}
	return s.write(next)
}
