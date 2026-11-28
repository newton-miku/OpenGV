//go:build windows

package main

import (
	"fmt"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"opengv/internal/winapi"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	procOpenClipboard    = user32.NewProc("OpenClipboard")
	procCloseClipboard   = user32.NewProc("CloseClipboard")
	procGetClipboardData = user32.NewProc("GetClipboardData")
	procSetClipboardData = user32.NewProc("SetClipboardData")
	procEmptyClipboard   = user32.NewProc("EmptyClipboard")
	procGlobalAlloc      = kernel32.NewProc("GlobalAlloc")
	procGlobalUnlock     = kernel32.NewProc("GlobalUnlock")
	procGlobalSize       = kernel32.NewProc("GlobalSize")
)

const (
	cfUnicodeText = 13
	gmemMoveable  = 0x0002
	maxClipboard  = maxClipboardBytes
)

// utf16PtrToString copies a NUL-terminated UTF-16 string. It replaces
// syscall.UTF16PtrToString, which this toolchain no longer exports.
func utf16PtrToString(p *uint16) string {
	if p == nil {
		return ""
	}
	buf := make([]uint16, 0, 64)
	for ptr := unsafe.Pointer(p); len(buf) < maxClipboard; ptr = unsafe.Add(ptr, 2) {
		ch := *(*uint16)(ptr)
		if ch == 0 {
			break
		}
		buf = append(buf, ch)
	}
	return string(utf16.Decode(buf))
}

func utf16FromString(s string) []uint16 {
	return append(utf16.Encode([]rune(s)), 0)
}

// ReadClipboardText returns the clipboard text, or an empty string when the
// clipboard holds no Unicode text.
func ReadClipboardText() (string, error) {
	if r, _, err := procOpenClipboard.Call(0); r == 0 {
		return "", fmt.Errorf("OpenClipboard failed: %v", err)
	}
	defer procCloseClipboard.Call()

	handle, _, _ := procGetClipboardData.Call(uintptr(cfUnicodeText))
	if handle == 0 {
		return "", nil
	}
	if size, _, _ := procGlobalSize.Call(handle); size == 0 {
		return "", fmt.Errorf("GlobalSize returned 0")
	}
	ptr := winapi.GlobalLockPtr(handle)
	if ptr == nil {
		return "", fmt.Errorf("GlobalLock failed")
	}
	defer procGlobalUnlock.Call(handle)
	return utf16PtrToString((*uint16)(ptr)), nil
}

// WriteClipboardText replaces the clipboard text. Once SetClipboardData
// succeeds the handle belongs to the clipboard and must not be freed here.
func WriteClipboardText(text string) error {
	buf := utf16FromString(text)
	handle, _, err := procGlobalAlloc.Call(uintptr(gmemMoveable), uintptr(len(buf)*2))
	if handle == 0 {
		return fmt.Errorf("GlobalAlloc failed: %v", err)
	}
	dst := winapi.GlobalLockPtr(handle)
	if dst == nil {
		return fmt.Errorf("GlobalLock failed: %v", err)
	}
	copy(unsafe.Slice((*uint16)(dst), len(buf)), buf)
	procGlobalUnlock.Call(handle)

	if r, _, err := procOpenClipboard.Call(0); r == 0 {
		return fmt.Errorf("OpenClipboard failed: %v", err)
	}
	defer procCloseClipboard.Call()
	if r, _, err := procEmptyClipboard.Call(); r == 0 {
		return fmt.Errorf("EmptyClipboard failed: %v", err)
	}
	if r, _, err := procSetClipboardData.Call(uintptr(cfUnicodeText), handle); r == 0 {
		return fmt.Errorf("SetClipboardData failed: %v", err)
	}
	return nil
}

// init wires the portable session hooks to the Win32 implementation.
func init() {
	clipboardRead, clipboardWrite = ReadClipboardText, WriteClipboardText
}
