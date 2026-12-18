// Package mygowindow adapts MyGo's Windows window hierarchy for native video.
package mygowindow

import (
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"

	"opengv/internal/nativevideo"
)

var findSurface = windows.NewLazySystemDLL("user32.dll").NewProc("FindWindowExW")

// NewVideo accepts Window.NativeHandle(). The transparent UI owns the upper
// DirectComposition target on the surface child. Attaching to the frame can
// succeed (including Present) without a visible picture, so never fall back
// to the frame if a future MyGo version changes this hierarchy.
func NewVideo(frame uintptr) *nativevideo.Renderer {
	return nativevideo.New(func() (uintptr, error) {
		if frame == 0 {
			return 0, errors.New("mygowindow: no session window")
		}
		class, _ := windows.UTF16PtrFromString("MyGoSurface")
		child, _, _ := findSurface.Call(frame, 0, uintptr(unsafe.Pointer(class)), 0)
		if child == 0 {
			return 0, errors.New("mygowindow: MyGoSurface missing")
		}
		var pid uint32
		if _, err := windows.GetWindowThreadProcessId(windows.HWND(child), &pid); err != nil || pid != windows.GetCurrentProcessId() {
			return 0, errors.New("mygowindow: invalid rendering surface owner")
		}
		return child, nil
	})
}
