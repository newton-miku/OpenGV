//go:build windows && cgo

package main

/*
#include <stdint.h>
void* ogv_shared_reader(void);
void ogv_shared_close(void*);
uint32_t ogv_shared_take(void*, uintptr_t, uint64_t, unsigned, unsigned, int*);
*/
import "C"

import (
	"errors"
	"fmt"
	"syscall"
	"unsafe"

	"opengv/internal/media"
)

// Require pixel evidence on both sides of the transition on the second
// device. A valid NV12 warm-up or a nonzero handle alone is insufficient.
type sharedProbe struct {
	reader          unsafe.Pointer
	frames, samples int
	dark, bright    bool
}

func (p *sharedProbe) open() error {
	p.reader = C.ogv_shared_reader()
	if p.reader == nil {
		return errors.New("could not create the shared-texture consumer device")
	}
	return nil
}

func (p *sharedProbe) close() { C.ogv_shared_close(p.reader) }

func (p *sharedProbe) take(dec *media.Decoder, c config, secondHalf bool) (bool, error) {
	handle, id, w, h := dec.TakeTexture()
	if handle == 0 {
		return false, nil
	}
	defer syscall.CloseHandle(syscall.Handle(handle))
	defer dec.Pop()
	if id == 0 || w != c.w || h != c.h || dec.Path() != "d3d11" {
		return false, fmt.Errorf("unexpected shared output: %dx%d id=%d path=%s", w, h, id, dec.Path())
	}
	var value C.int
	var pixel *C.int
	if !p.dark || (secondHalf && !p.bright) {
		pixel = &value
	}
	if hr := C.ogv_shared_take(p.reader, C.uintptr_t(handle), C.uint64_t(id), C.uint(w), C.uint(h), pixel); hr != 0 {
		return false, fmt.Errorf("shared texture import or synchronization failed: 0x%08x", uint32(hr))
	}
	p.frames++
	if pixel != nil {
		p.samples++
		p.dark = p.dark || (!secondHalf && value < 80)
		p.bright = p.bright || (p.dark && secondHalf && value > 165)
	}
	return true, nil
}

func (p *sharedProbe) verify() error {
	if p.frames < 2 || !p.dark || !p.bright {
		return errors.New("shared BGRA output did not reproduce the dark-to-bright transition")
	}
	return nil
}
