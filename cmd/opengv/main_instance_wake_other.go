//go:build !windows

package main

// Stubs for platforms without Win32 message dispatch.
func wakeMainInstance()                {}
func handleWakeMessage(_ uintptr) bool { return false }
