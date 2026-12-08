package proto

import (
	"encoding/binary"
	"errors"
)

const (
	QualityMessageSize = 8
	MinQualityKbps     = 1000
	MaxQualityKbps     = 200000
	// MinQualityFPS and MaxQualityFPS bound a requested cadence. 4K240 needs
	// the top of that range; a host that cannot run a cadence clamps it and
	// reports the value it applied instead of reporting the request.
	MinQualityFPS = 15
	MaxQualityFPS = 240
)

// QualityChange carries a bitrate-only request or its matching result.
// In a result, Kbps=0 means the encoder did not apply the change.
type QualityChange struct{ ID, Kbps uint32 }

func ValidQualityKbps(kbps uint32) bool { return kbps >= MinQualityKbps && kbps <= MaxQualityKbps }

func (q QualityChange) Marshal() []byte {
	var b [QualityMessageSize]byte
	binary.LittleEndian.PutUint32(b[:], q.ID)
	binary.LittleEndian.PutUint32(b[4:], q.Kbps)
	return b[:]
}

// QualitySettings carries every picture option in one request. FPS=0 keeps the
// current frame rate; Color is always absolute because HDR changes the format.
// In a result, Kbps=0 means the encoder rejected the bitrate, and Color is the
// mode the pipeline actually applied.
type QualitySettings struct{ ID, Kbps, FPS, Color uint32 }

const QualitySettingsSize = 16

const (
	QualityColorStandard uint32 = iota // 8-bit 4:2:0, BT.601/709
	QualityColorTrue                   // 4:4:4 true color
	QualityColorHDR                    // 10-bit HDR
)

func ValidQualityFPS(fps uint32) bool {
	return fps == 0 || (fps >= MinQualityFPS && fps <= MaxQualityFPS)
}

func ValidQualityColor(color uint32) bool { return color <= QualityColorHDR }

func (q QualitySettings) Marshal() []byte {
	var b [QualitySettingsSize]byte
	binary.LittleEndian.PutUint32(b[:], q.ID)
	binary.LittleEndian.PutUint32(b[4:], q.Kbps)
	binary.LittleEndian.PutUint32(b[8:], q.FPS)
	binary.LittleEndian.PutUint32(b[12:], q.Color)
	return b[:]
}

func ParseQualitySettings(b []byte) (QualitySettings, error) {
	if len(b) != QualitySettingsSize {
		return QualitySettings{}, errors.New("invalid quality settings length")
	}
	q := QualitySettings{
		binary.LittleEndian.Uint32(b[:]), binary.LittleEndian.Uint32(b[4:]),
		binary.LittleEndian.Uint32(b[8:]), binary.LittleEndian.Uint32(b[12:]),
	}
	if q.ID == 0 || (q.Kbps != 0 && !ValidQualityKbps(q.Kbps)) || !ValidQualityFPS(q.FPS) || !ValidQualityColor(q.Color) {
		return QualitySettings{}, errors.New("invalid quality settings value")
	}
	return q, nil
}

func ParseQualityChange(b []byte) (QualityChange, error) {
	if len(b) != QualityMessageSize {
		return QualityChange{}, errors.New("invalid quality message length")
	}
	q := QualityChange{binary.LittleEndian.Uint32(b), binary.LittleEndian.Uint32(b[4:])}
	if q.ID == 0 || (q.Kbps != 0 && !ValidQualityKbps(q.Kbps)) {
		return QualityChange{}, errors.New("invalid quality message value")
	}
	return q, nil
}
