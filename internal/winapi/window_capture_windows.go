package winapi

/*
#cgo LDFLAGS: -ldwmapi -ld3d11 -lruntimeobject -lshell32
#include <stdint.h>
int ogv_proxy_taskbar(uintptr_t, uint32_t);
int ogv_window_supported(void);
int ogv_window_details(uintptr_t, uint32_t, uint32_t, uint16_t*, uint8_t*, int*, int*);
int ogv_window_resize(uintptr_t, uint32_t, uint32_t, int, int, int, int);
int ogv_window_state(uintptr_t, uint32_t, uint32_t);
int ogv_window_hints(uintptr_t, uint32_t, uint32_t, int, int, int*, int*, int*);
int ogv_window_point(uintptr_t, uint32_t, uint32_t, int, int, int, int, int, int);
void* ogv_window_open(uintptr_t, const char**, int32_t*);
int ogv_window_read(void*, int, int*, int*, int*, int*, uint8_t**);
void ogv_window_close(void*);
*/
import "C"

import (
	"fmt"
	"image"
	"syscall"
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

// InputHints returns a standard pointer shape and a frame-relative system
// caret, if any. A custom-drawn caret is not inferred from pixels or text.
func (w ShareableWindow) InputHints(size image.Point) (cursor byte, x, y, height int) {
	var cx, cy, ch C.int
	shape := C.ogv_window_hints(C.uintptr_t(w.WindowID), C.uint32_t(w.ProcessID), C.uint32_t(w.ThreadID), C.int(size.X), C.int(size.Y), &cx, &cy, &ch)
	return byte(shape), int(cx), int(cy), int(ch)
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
	c, _ := TryWindowCapture(w)
	return c
}

// TryWindowCapture reports only the failing Windows operation and HRESULT.
// Never include window titles, handles or device data in diagnostics.
func TryWindowCapture(w ShareableWindow) (*WindowCapture, error) {
	if ok, mini := w.State(); !ok || mini {
		return nil, fmt.Errorf("WGC: target is no longer visible")
	}
	var stage *C.char
	var code C.int32_t
	p := C.ogv_window_open(C.uintptr_t(w.WindowID), &stage, &code)
	if p == nil {
		if uint32(code) == 0x80070005 { // E_ACCESSDENIED
			return nil, fmt.Errorf("WGC %s: HRESULT 0x%08X: %w", C.GoString(stage), uint32(code), syscall.ERROR_ACCESS_DENIED)
		}
		return nil, fmt.Errorf("WGC %s: HRESULT 0x%08X", C.GoString(stage), uint32(code))
	}
	return &WindowCapture{p}, nil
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

// WindowDetails is read only after a window is opened. Icon contains 32x32
// premultiplied RGBA pixels if the source has a usable application icon.
type WindowDetails struct {
	DPI       int
	Resizable bool
	Title     string
	Icon      []byte
}

func (w ShareableWindow) Details(withIcon bool) (WindowDetails, bool) {
	var title [256]uint16
	var icon []byte
	var pixels *C.uint8_t
	if withIcon {
		icon = make([]byte, 32*32*4)
		pixels = (*C.uint8_t)(&icon[0])
	}
	var dpi, resize C.int
	v := C.ogv_window_details(C.uintptr_t(w.WindowID), C.uint32_t(w.ProcessID), C.uint32_t(w.ThreadID), (*C.uint16_t)(&title[0]), pixels, &dpi, &resize)
	if v == 0 {
		return WindowDetails{}, false
	}
	if v != 2 {
		icon = nil
	}
	return WindowDetails{DPI: int(dpi), Resizable: resize != 0, Title: syscall.UTF16ToString(title[:]), Icon: icon}, true
}

// ResizeVisible accepts dimensions in DIPs and checks the source's last
// captured physical size. The only permitted change is to its size.
func (w ShareableWindow) ResizeVisible(frame image.Point, width, height int) bool {
	return C.ogv_window_resize(C.uintptr_t(w.WindowID), C.uint32_t(w.ProcessID), C.uint32_t(w.ThreadID), C.int(frame.X), C.int(frame.Y), C.int(width), C.int(height)) != 0
}
