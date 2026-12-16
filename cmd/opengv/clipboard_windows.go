//go:build windows

package main

import "opengv/internal/winapi"

// Other viewer processes share the OS clipboard, but not our echo cursor.
func init() {
	clipboardWrite, clipboardSequence = winapi.ClipWriteText, winapi.ClipSeq
	clipboardRead = func() (string, error) {
		text, overLimit, err := winapi.ClipReadLocalTextStatus()
		if overLimit {
			return "", errClipboardTooLarge
		}
		return text, err
	}
}
