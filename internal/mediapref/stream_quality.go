package mediapref

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"

	"opengv/internal/desktopcore"
	"opengv/internal/proto"
)

// StreamQuality is the local controller's saved preference, never a server limit.
// It lives apart from the two preview switches: older builds can still edit those.
type StreamQuality struct {
	Kbps int32 `json:"kbps"`
	FPS  int32 `json:"fps"`
}

func (q StreamQuality) Valid() bool {
	return proto.ValidQualityKbps(uint32(q.Kbps)) && slices.Contains(desktopcore.FrameRateTiers(), q.FPS)
}

type StreamQualityStore struct{ Path string }
type streamRecord struct {
	Version int `json:"version"`
	StreamQuality
}

func LocalStreamQualityStore() (StreamQualityStore, error) {
	media, err := LocalStore()
	if err != nil {
		return StreamQualityStore{}, err
	}
	return StreamQualityStore{Path: filepath.Join(filepath.Dir(media.Path), "stream-quality.json")}, nil
}

// Read returns only explicitly saved values; a missing record never writes a guess to disk.
func (s StreamQualityStore) Read() (StreamQuality, bool, error) {
	if s.Path == "" {
		return StreamQuality{}, false, errors.New("本机画质设置目录不可用")
	}
	f, err := os.Open(s.Path)
	if errors.Is(err, os.ErrNotExist) {
		return StreamQuality{}, false, nil
	}
	if err != nil {
		return StreamQuality{}, false, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil {
		return StreamQuality{}, false, err
	}
	var rec streamRecord
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if len(b) > maxSize || dec.Decode(&rec) != nil || rec.Version != 1 || !rec.StreamQuality.Valid() || dec.Decode(new(json.RawMessage)) != io.EOF {
		return StreamQuality{}, false, errors.New("本机画质设置格式或版本未识别")
	}
	return rec.StreamQuality, true, nil
}

func (s StreamQualityStore) Save(q StreamQuality) error {
	if !q.Valid() {
		return errors.New("请选择 30、60、90、120、144、165 或 240 FPS；码率范围为 1–200 Mbps")
	}
	if _, _, err := s.Read(); err != nil {
		return err
	}
	return writePreferenceJSON(s.Path, ".stream-quality-*.tmp", streamRecord{Version: 1, StreamQuality: q})
}

// Clear returns future connections to automatic selection. Only remove a valid
// explicit record, never a future or unrecognized format.
func (s StreamQualityStore) Clear() error {
	_, ok, err := s.Read()
	if err != nil || !ok {
		return err
	}
	err = os.Remove(s.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// SessionStreamQuality distinguishes a fresh installation from an unreadable profile.
// A recommendation belongs to this connection, not to the preference file.
func SessionStreamQuality() (q StreamQuality, automatic bool, manual bool) {
	s, err := LocalStreamQualityStore()
	if err != nil {
		return StreamQuality{}, false, false
	}
	return s.sessionChoice()
}

func (s StreamQualityStore) sessionChoice() (StreamQuality, bool, bool) {
	q, present, err := s.Read()
	if err != nil {
		return StreamQuality{}, false, false
	}
	return q, !present, present
}

// SavedStreamQuality remains an explicit-preference-only reader for older callers.
func SavedStreamQuality() (kbps, fps int32, ok bool) {
	s, err := LocalStreamQualityStore()
	if err != nil {
		return 0, 0, false
	}
	q, ok, err := s.Read()
	if err != nil || !ok {
		return 0, 0, false
	}
	return q.Kbps, q.FPS, true
}
