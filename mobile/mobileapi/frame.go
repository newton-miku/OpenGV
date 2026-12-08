package mobileapi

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
