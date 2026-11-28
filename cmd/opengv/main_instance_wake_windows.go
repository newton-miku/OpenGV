package main

import (
	"syscall"
	"unsafe"
)

var (
	user32wake   = syscall.NewLazyDLL("user32.dll")
	findWindowW  = user32wake.NewProc("FindWindowW")
	regWinMsg    = user32wake.NewProc("RegisterWindowMessageW")
	postMessageW = user32wake.NewProc("PostMessageW")
)

// wakeMessageName is a named Windows message so only OpenGV windows react.
const wakeMessageName = "OpenGV.WakeMainWindow.v1"

// registeredWakeMsg holds the per-session WM value (0 on failure).
var registeredWakeMsg uintptr

func init() {
	name, _ := syscall.UTF16PtrFromString(wakeMessageName)
	registeredWakeMsg, _, _ = regWinMsg.Call(uintptr(unsafe.Pointer(name)))
}

// wakeMainInstance posts the registered message to all top-level windows so the
// already-running instance restores and foregrounds its main window.
func wakeMainInstance() {
	if registeredWakeMsg == 0 {
		return
	}
	const hwndBroadcast = 0xFFFF
	postMessageW.Call(hwndBroadcast, registeredWakeMsg, 0, 0)
}

// handleWakeMessage returns true when msg == registeredWakeMsg and the
// caller should restore/foreground the main window.
func handleWakeMessage(msg uintptr) bool {
	return registeredWakeMsg != 0 && msg == registeredWakeMsg
}
