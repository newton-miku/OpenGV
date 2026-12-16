package proto

import (
	"encoding/binary"
	"errors"
)

const (
	MaxRepairFragments = 256
	VideoRepairSize    = 8
)

// VideoRepair names one or two missing fragments, not a range. It is
// only sent on a negotiated LAN control stream; no media address or
// arbitrary byte offset is accepted. FrameID wraps, including zero.
type VideoRepair struct {
	FrameID, FragCount, First, Last uint16
}

func (r VideoRepair) Valid() bool {
	return r.FragCount >= 2 && r.FragCount <= MaxRepairFragments &&
		r.First <= r.Last && r.Last < r.FragCount
}

func (r VideoRepair) Marshal() []byte {
	var b [VideoRepairSize]byte
	binary.LittleEndian.PutUint16(b[:], r.FrameID)
	binary.LittleEndian.PutUint16(b[2:], r.FragCount)
	binary.LittleEndian.PutUint16(b[4:], r.First)
	binary.LittleEndian.PutUint16(b[6:], r.Last)
	return b[:]
}

func ParseVideoRepair(b []byte) (VideoRepair, error) {
	if len(b) == VideoRepairSize {
		r := VideoRepair{
			FrameID: binary.LittleEndian.Uint16(b), FragCount: binary.LittleEndian.Uint16(b[2:]),
			First: binary.LittleEndian.Uint16(b[4:]), Last: binary.LittleEndian.Uint16(b[6:]),
		}
		if r.Valid() {
			return r, nil
		}
	}
	return VideoRepair{}, errors.New("invalid video repair request")
}
