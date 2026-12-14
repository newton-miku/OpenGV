package mobileapi

import "opengv/internal/desktopcore"

// Frame is immutable and belongs to a single decoder epoch. Times are microseconds.
// Byte slices returned to JNI are independent; a delta picture normally has no SPS/PPS.
type Frame struct {
	epoch, pts, width, height int64
	key                       bool
	data, sps, pps            []byte
}

func (f *Frame) Epoch() int64 {
	if f == nil {
		return 0
	}
	return f.epoch
}
func (f *Frame) TimeUs() int64 {
	if f == nil {
		return 0
	}
	return f.pts
}
func (f *Frame) Width() int64 {
	if f == nil {
		return 0
	}
	return f.width
}
func (f *Frame) Height() int64 {
	if f == nil {
		return 0
	}
	return f.height
}
func (f *Frame) Key() bool { return f != nil && f.key }
func (f *Frame) Data() []byte {
	if f == nil {
		return nil
	}
	return append([]byte(nil), f.data...)
}
func (f *Frame) SPS() []byte {
	if f == nil {
		return nil
	}
	return append([]byte(nil), f.sps...)
}
func (f *Frame) PPS() []byte {
	if f == nil {
		return nil
	}
	return append([]byte(nil), f.pps...)
}

// AVCSample returns an independent four-byte big-endian length-prefixed
// sample (not an avcC configuration record), or nil if no picture is usable.
func (f *Frame) AVCSample() []byte {
	if f == nil {
		return nil
	}
	return desktopcore.LengthPrefixedAVC(f.data)
}

// RawSPS and RawPPS omit the four-byte start codes supplied by AVCGate.
// Use them only when configuring the decoder on a key frame.
func (f *Frame) RawSPS() []byte {
	if f == nil || len(f.sps) <= 4 {
		return nil
	}
	return append([]byte(nil), f.sps[4:]...)
}
func (f *Frame) RawPPS() []byte {
	if f == nil || len(f.pps) <= 4 {
		return nil
	}
	return append([]byte(nil), f.pps[4:]...)
}
