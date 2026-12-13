package main

import (
	"github.com/egoist/mygo"
	"golang.org/x/sys/windows"

	"opengv/internal/desktopui"
	"opengv/internal/winapi"
)

const desktopMouseID = 3

var (
	desktopMouseCallback = windows.NewCallback(desktopMouseMessage)
	desktopMice          = map[uintptr]*desktopui.Session{} // MyGo UI thread
)

// Register the mouse only while the user controls a game in this window.
// The remote hint cannot arm a surface, activate a window or override blur.
func bindDesktopMouse(w *mygo.Window, s *desktopui.Session) {
	h := w.NativeHandle()
	if h == 0 || mainSetSubclass.Find() != nil || mainNextSubclass.Find() != nil || mainDelSubclass.Find() != nil {
		return
	}
	if ok, _, _ := mainSetSubclass.Call(h, desktopMouseCallback, desktopMouseID, desktopMouseCallback); ok == 0 {
		return
	}
	s.OnCaptureMouse = func(on bool) bool {
		if !on {
			delete(desktopMice, h)
			winapi.StopRawMouse(h)
			return true
		}
		if !winapi.StartRawMouse(h) {
			return false
		}
		desktopMice[h] = s
		return true
	}
}

func desktopMouseMessage(hwnd, msg, wp, lp, id, callback uintptr) uintptr {
	if s := desktopMice[hwnd]; s != nil {
		switch msg {
		case 0xff: // WM_INPUT: forward only foreground relative motion, never buttons twice
			if wp&0xff == 0 {
				if x, y, ok := winapi.RawMotion(hwnd, lp); ok {
					s.RawMouse(x, y)
				} else {
					s.MouseUnavailable()
				}
			}
		case 0x06: // WM_ACTIVATE, WA_INACTIVE
			if wp&0xffff == 0 {
				s.ResetInput()
			}
		case 0x02, 0x08, 0x7e, fixedMainNCDestroy: // destroy, kill focus, display change, NC destroy
			s.ResetInput()
		case 0x1f, 0x231, 0x211: // cancel, move/size, menu
			s.ResetInput()
		}
	}
	if msg == fixedMainNCDestroy {
		mainDelSubclass.Call(hwnd, callback, id)
	}
	// DefWindowProc must still clean up RIM_INPUT, including ignored packets.
	r, _, _ := mainNextSubclass.Call(hwnd, msg, wp, lp)
	return r
}
