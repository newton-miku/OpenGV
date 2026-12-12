package winapi

/*
#include <stdint.h>
uintptr_t ogv_hidden_pointer(int x, int y, int w, int h, int* cx, int* cy, int* flags);
int ogv_start_mouse(uintptr_t window);
void ogv_stop_mouse(uintptr_t window);
int ogv_raw_motion(uintptr_t window, uintptr_t handle, int* dx, int* dy);
*/
import "C"

// HiddenPointer is only used locally. The zero value means visible or unknown.
type HiddenPointer struct {
	Window             uintptr
	CenterX, CenterY   int
	Confined, Centered bool
}

func ObservePointer(x, y, width, height int) HiddenPointer {
	var cx, cy, flags C.int
	h := C.ogv_hidden_pointer(C.int(x), C.int(y), C.int(width), C.int(height), &cx, &cy, &flags)
	return HiddenPointer{uintptr(h), int(cx), int(cy), flags&1 != 0, flags&2 != 0}
}

// StartRawMouse and StopRawMouse must run on the foreground window's UI thread.
func StartRawMouse(window uintptr) bool { return C.ogv_start_mouse(C.uintptr_t(window)) != 0 }
func StopRawMouse(window uintptr)       { C.ogv_stop_mouse(C.uintptr_t(window)) }

// RawMotion returns false when capture should be abandoned (e.g. a pen).
func RawMotion(window, handle uintptr) (x, y int32, ok bool) {
	var dx, dy C.int
	status := C.ogv_raw_motion(C.uintptr_t(window), C.uintptr_t(handle), &dx, &dy)
	return int32(dx), int32(dy), status >= 0
}
