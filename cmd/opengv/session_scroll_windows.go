package main

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

func liveWheelDIPs() float64 {
	// Match how MyGo v0.10 converts WHEEL_DELTA to local scroll DIPs.
	const spiGetWheelScrollLines = 0x0068
	proc := windows.NewLazySystemDLL("user32.dll").NewProc("SystemParametersInfoW")
	var lines uint32
	ok, _, _ := proc.Call(spiGetWheelScrollLines, 0, uintptr(unsafe.Pointer(&lines)), 0)
	if ok == 0 || lines == 0 || lines >= 100 {
		lines = 3
	}
	return float64(lines) * 33
}
