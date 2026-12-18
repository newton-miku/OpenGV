// Package nativevideo presents decoded pictures on a dedicated D3D11 device.
// The owner provides a transparent window. No GUI toolkit owns a frame or
// takes part in the render loop.
package nativevideo

import (
	"errors"
	"syscall"
)

var (
	ErrShared   = errors.New("shared texture import failed")
	ErrOccluded = errors.New("video surface hidden")
	ErrBusy     = errors.New("video surface busy")
)

type Scale uint8

const (
	Contain Scale = iota
	Cover
	Stretch
	Original
)

// Frame carries exactly one tightly packed image, or one duplicated shared
// texture handle. Submit transfers ownership even when the frame is dropped.
// Optional callbacks must be short and must not wait for the window thread.
// Release may run on the submitter, all other callbacks on the render thread.
type Frame struct {
	Width, Height        int
	NV12, RGBA           []byte
	Handle               uintptr
	TextureID            uint64
	OnDrawn, OnPresented func()
	OnFailure            func(error)
	Release              func()

	// The renderer fills in these fields using the latest window layout.
	Scale Scale
	DPI   float32

	// Assigned once per active picture by the render worker. Retries and
	// redraws keep it. Zero disables shared snapshot reuse.
	sequence uint64
}

func (f Frame) valid() bool {
	w, h := f.Width, f.Height
	if w <= 0 || h <= 0 || w > 16384 || h > 16384 {
		return false
	}
	switch {
	case f.Handle != 0:
		return f.TextureID != 0 && f.NV12 == nil && f.RGBA == nil
	case f.NV12 != nil:
		return (w|h)&1 == 0 && len(f.NV12) == w*h*3/2 && f.RGBA == nil
	default:
		return len(f.RGBA) == w*h*4
	}
}

func (f *Frame) release() {
	if f.Handle != 0 {
		_ = syscall.CloseHandle(syscall.Handle(f.Handle))
	}
	if f.Release != nil {
		f.Release()
	}
	*f = Frame{}
}
