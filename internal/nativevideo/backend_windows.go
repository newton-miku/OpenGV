//go:build windows && cgo

package nativevideo

/*
#cgo CXXFLAGS: -std=c++17 -O2
#cgo LDFLAGS: -lstdc++ -ld3d11 -ldxgi -ldcomp -ld3dcompiler_47 -luser32 -lole32
#include "backend_windows.h"
*/
import "C"

import (
	"errors"
	"fmt"
	"math"
)

// The owning worker keeps all calls, including close, on one OS thread.
type backend struct{ ptr *C.ogv_video_backend }

func openBackend(hwnd uintptr) (*backend, error) {
	b := &backend{}
	if err := videoResult(C.ogv_video_open(C.uintptr_t(hwnd), &b.ptr)); err != nil {
		return nil, err
	}
	return b, nil
}

func videoResult(r C.ogv_video_result) error {
	switch r.status {
	case C.OGV_VIDEO_OK:
		return nil
	case C.OGV_VIDEO_BUSY:
		return ErrBusy
	case C.OGV_VIDEO_OCCLUDED:
		return ErrOccluded
	case C.OGV_VIDEO_SHARED:
		return fmt.Errorf("%w: %s (0x%08x)", ErrShared, C.GoString(r.operation), uint32(r.code))
	default:
		return fmt.Errorf("nativevideo: %s (0x%08x)", C.GoString(r.operation), uint32(r.code))
	}
}

func (b *backend) draw(f Frame, top int) error {
	if b == nil || b.ptr == nil {
		return errors.New("nativevideo: backend closed")
	}
	if !f.valid() {
		if f.Handle != 0 {
			return fmt.Errorf("%w: invalid texture descriptor", ErrShared)
		}
		return errors.New("nativevideo: invalid frame")
	}
	frame := C.ogv_video_frame{
		width: C.uint32_t(f.Width), height: C.uint32_t(f.Height),
		top:   C.uint32_t(min(max(top, 0), math.MaxInt32)),
		scale: C.uint32_t(f.Scale), dpi: C.float(f.DPI),
		handle: C.uintptr_t(f.Handle), texture_id: C.uint64_t(f.TextureID),
		sequence: C.uint64_t(f.sequence),
	}
	var pixels *C.uint8_t
	if f.RGBA != nil {
		frame.rgba = 1
		pixels = (*C.uint8_t)(&f.RGBA[0])
	} else if f.NV12 != nil {
		pixels = (*C.uint8_t)(&f.NV12[0])
	}
	// D3D consumes CPU pixels synchronously. The native backend borrows the
	// handle only for import. Only the worker owns and closes it.
	if err := videoResult(C.ogv_video_draw(b.ptr, frame, pixels)); err != nil {
		return err
	}
	if f.OnDrawn != nil {
		f.OnDrawn()
	}
	return videoResult(C.ogv_video_present(b.ptr))
}

func (b *backend) close() {
	if b != nil && b.ptr != nil {
		C.ogv_video_close(b.ptr)
		b.ptr = nil
	}
}
