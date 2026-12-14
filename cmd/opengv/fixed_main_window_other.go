//go:build !windows

package main

// Other platforms use MyGo's native WindowOptions.
func installFixedMainWindow(_ uintptr, _ func()) error { return nil }
