package main

import (
	"errors"
	"fmt"

	"golang.org/x/sys/windows"
)

const (
	fixedMainSysCommand = 0x0112 // WM_SYSCOMMAND
	fixedMainNCDestroy  = 0x0082 // WM_NCDESTROY
	fixedMainSize       = 0xf000 // SC_SIZE
	fixedMainMaximize   = 0xf030 // SC_MAXIMIZE
	fixedMainSubclassID = 1
)

var (
	// Only the main UI thread installs, dispatches and clears this callback.
	mainWake         func()
	mainComctl32     = windows.NewLazySystemDLL("comctl32.dll")
	mainSetSubclass  = mainComctl32.NewProc("SetWindowSubclass")
	mainDelSubclass  = mainComctl32.NewProc("RemoveWindowSubclass")
	mainNextSubclass = mainComctl32.NewProc("DefSubclassProc")
	mainSubclassProc = windows.NewCallback(dispatchFixedMainWindow)
)

func blocksFixedMainCommand(message, command uintptr) bool {
	if message != fixedMainSysCommand {
		return false
	}
	// Win32 reserves the low four bits of WM_SYSCOMMAND's wParam.
	switch command & 0xfff0 {
	case fixedMainSize, fixedMainMaximize:
		return true
	}
	return false
}

// MyGo removes the native maximize/resize affordances, but DefWindowProc can
// still honor a direct system command. Install only on our main window, on
// the thread that created it. Let move, minimize, restore, close and DPI
// changes pass through to MyGo, and leave session windows entirely alone.
func installFixedMainWindow(hwnd uintptr, wake func()) error {
	var pid uint32
	thread, err := windows.GetWindowThreadProcessId(windows.HWND(hwnd), &pid)
	if err != nil {
		return fmt.Errorf("get main window owner: %w", err)
	}
	if hwnd == 0 || thread == 0 || thread != windows.GetCurrentThreadId() || pid != windows.GetCurrentProcessId() {
		return errors.New("main window must belong to the calling UI thread")
	}
	for _, proc := range []*windows.LazyProc{mainSetSubclass, mainDelSubclass, mainNextSubclass} {
		if err := proc.Find(); err != nil {
			return err
		}
	}
	if ok, _, _ := mainSetSubclass.Call(hwnd, mainSubclassProc, fixedMainSubclassID, mainSubclassProc); ok == 0 {
		return errors.New("SetWindowSubclass failed for the main window")
	}
	mainWake = wake
	return nil
}

func dispatchFixedMainWindow(hwnd, message, wParam, lParam, subclassID, proc uintptr) uintptr {
	if blocksFixedMainCommand(message, wParam) {
		return 0
	}
	if handleWakeMessage(message) {
		// A second OpenGV launch sent us this; restore and foreground this window.
		if mainWake != nil {
			mainWake()
		}
		return 0
	}
	if message == fixedMainNCDestroy {
		mainWake = nil
		mainDelSubclass.Call(hwnd, proc, subclassID)
	}
	result, _, _ := mainNextSubclass.Call(hwnd, message, wParam, lParam)
	return result
}
