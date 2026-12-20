package proto

import (
	"encoding/binary"
	"errors"
)

const (
	CtrlStreamSize               = 66
	StreamSizeRequestSize        = 12
	StreamNative          uint32 = 1
)

func ValidStreamTier(t uint32) bool {
	switch t {
	case StreamNative, 720, 1080, 1440, 2160:
		return true
	}
	return false
}

// FitStream is deliberately never an upscale. Use the long/short edges
// rather than assuming landscape, including for portrait and ultrawide.
func FitStream(w, h int, tier uint32) (int, int) {
	if !ValidNV12Dimensions(uint32(w), uint32(h)) || w > 8192 || h > 8192 || w <= 0 || h <= 0 || !ValidStreamTier(tier) {
		return 0, 0
	}
	if tier == StreamNative {
		return w, h
	}
	long, short := int(tier)*16/9, int(tier)
	if h > w {
		long, short = short, long
	}
	if w > long || h > short {
		if w*short >= h*long {
			w, h = long, h*long/w
		} else {
			w, h = w*short/h, short
		}
	}
	w, h = w&^1, h&^1
	if w < 2 || h < 2 {
		return 0, 0
	}
	return w, h
}

// Keep V1 display changes byte-for-byte compatible. A resize reuses the
// same acknowledgement, sequence boundary, and IDR recovery as a switch.
func (r DisplaySwitchRequest) MarshalStreamSize() []byte {
	b := make([]byte, StreamSizeRequestSize)
	copy(b, r.Marshal())
	binary.LittleEndian.PutUint32(b[8:], r.Tier)
	return b
}

func ParseStreamSizeRequest(b []byte) (DisplaySwitchRequest, error) {
	if len(b) != StreamSizeRequestSize || !ValidStreamTier(binary.LittleEndian.Uint32(b[8:])) {
		return DisplaySwitchRequest{}, errors.New("invalid stream size")
	}
	r, err := ParseDisplaySwitchRequest(b[:DisplaySwitchRequestSize])
	if err != nil {
		return DisplaySwitchRequest{}, err
	}
	r.Tier = binary.LittleEndian.Uint32(b[8:])
	return r, nil
}
