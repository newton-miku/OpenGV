package winapi

/*
#cgo LDFLAGS: -ldwmapi -ld3d11 -lruntimeobject -lshell32
#include <stdint.h>
int ogv_proxy_taskbar(uintptr_t, uint32_t);
int ogv_window_supported(void);
int ogv_window_state(uintptr_t, uint32_t, uint32_t);
int ogv_window_point(uintptr_t, uint32_t, uint32_t, int, int, int, int, int, int);
void* ogv_window_open(uintptr_t);
int ogv_window_read(void*, int, int*, int*, int*, int*, uint8_t**);
void ogv_window_close(void*);
*/
import "C"

import (
	"image"
	"unsafe"
)

// SetProxyTaskbarGroup assigns a separate taskbar identity to our local proxy.
// Pass zero before destroying it to remove the temporary property store values.
func SetProxyTaskbarGroup(hwnd uintptr, stream uint32) bool {
	return C.ogv_proxy_taskbar(C.uintptr_t(hwnd), C.uint32_t(stream)) != 0
}

func WindowCaptureSupported() bool { return C.ogv_window_supported() != 0 }

func (w ShareableWindow) State() (available, minimized bool) {
	v := C.ogv_window_state(C.uintptr_t(w.WindowID), C.uint32_t(w.ProcessID), C.uint32_t(w.ThreadID))
	return v != 0, v == 2
}

// PrepareInput checks the current target, focus and hit-test before any event.
// No desktop input rectangle or cursor clip is changed by the proxy.
func (w ShareableWindow) PrepareInput(size image.Point, x, y int32, activate, keyboard bool) bool {
	flag := func(b bool) C.int {
		if b {
			return 1
		}
		return 0
	}
	return C.ogv_window_point(C.uintptr_t(w.WindowID), C.uint32_t(w.ProcessID), C.uint32_t(w.ThreadID), C.int(size.X), C.int(size.Y), C.int(x), C.int(y), flag(activate), flag(keyboard)) != 0
}

// OpenWindowCapture, Next and Close belong to one locked worker thread.
type WindowCapture struct{ ptr unsafe.Pointer }

func OpenWindowCapture(w ShareableWindow) *WindowCapture {
	if ok, mini := w.State(); !ok || mini {
		return nil
	}
	p := C.ogv_window_open(C.uintptr_t(w.WindowID))
	if p == nil {
		return nil
	}
	return &WindowCapture{p}
}

// Next borrows an RGBA frame until the next read. A nil image with ok=true
// means the source is idle or the pool is being resized; size is unscaled.
func (c *WindowCapture) Next(maxEdge int) (frame *image.RGBA, size image.Point, ok bool) {
	if c == nil || c.ptr == nil || maxEdge < 1 || maxEdge > 4096 {
		return nil, size, false
	}
	var w, h, sw, sh C.int
	var data *C.uint8_t
	n := C.ogv_window_read(c.ptr, C.int(maxEdge), &w, &h, &sw, &sh, &data)
	size = image.Pt(int(sw), int(sh))
	if n != 1 {
		return nil, size, n == 0
	}
	return &image.RGBA{Pix: unsafe.Slice((*byte)(unsafe.Pointer(data)), int(w*h*4)), Stride: int(w) * 4, Rect: image.Rect(0, 0, int(w), int(h))}, size, true
}

func (c *WindowCapture) Close() {
	if c != nil && c.ptr != nil {
		C.ogv_window_close(c.ptr)
		c.ptr = nil
	}
}
