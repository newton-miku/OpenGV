package main

import (
	"github.com/egoist/mygo/ui"

	"opengv/internal/proto"
)

type liveKeySpec struct {
	vk, scan, extended int32
}

var (
	liveLetterScans   = [...]byte{0x1e, 0x30, 0x2e, 0x20, 0x12, 0x21, 0x22, 0x23, 0x17, 0x24, 0x25, 0x26, 0x32, 0x31, 0x18, 0x19, 0x10, 0x13, 0x1f, 0x14, 0x16, 0x2f, 0x11, 0x2d, 0x15, 0x2c}
	liveFunctionScans = [...]byte{0x3b, 0x3c, 0x3d, 0x3e, 0x3f, 0x40, 0x41, 0x42, 0x43, 0x44, 0x57, 0x58}
	livePadScans      = [...]byte{0x4f, 0x50, 0x51, 0x4b, 0x4c, 0x4d, 0x47, 0x48, 0x49, 0x52}
)

// These are Windows host keys, independent of the client's keyboard layout.
// The existing Windows receiver prefers scan plus E0 when a scan is present.
// Only keys delivered to the focused canvas are mapped; no text events,
// synthetic system chords, or keys with an unknown physical position.
func liveWindowsKey(ev ui.InputEvent) (proto.InputEvent, bool) {
	if ev.Kind != ui.InputKeyDown && ev.Kind != ui.InputKeyUp {
		return proto.InputEvent{}, false
	}
	code := ev.Code
	var k liveKeySpec
	switch {
	case code >= ui.CodeKeyA && code <= ui.CodeKeyZ:
		n := int32(code - ui.CodeKeyA)
		k = liveKeySpec{'A' + n, int32(liveLetterScans[n]), 0}
	case code >= ui.CodeDigit1 && code <= ui.CodeDigit0:
		n := int32(code - ui.CodeDigit1)
		k = liveKeySpec{'0' + (n+1)%10, n + 2, 0}
	case code >= ui.CodeF1 && code <= ui.CodeF12:
		n := int32(code - ui.CodeF1)
		k = liveKeySpec{0x70 + n, int32(liveFunctionScans[n]), 0}
	case code >= ui.CodeNumpad1 && code <= ui.CodeNumpad0:
		n := int32(code - ui.CodeNumpad1)
		k = liveKeySpec{0x60 + (n+1)%10, int32(livePadScans[n]), 0}
	default:
		k = liveOtherKeys[code]
	}
	if k.vk == 0 {
		return proto.InputEvent{}, false
	}
	return proto.InputEvent{Type: proto.InKey, P1: k.vk, P2: k.scan, P3: liveInputBit(ev.Kind == ui.InputKeyDown), P4: k.extended}, true
}

var liveOtherKeys = map[ui.KeyCode]liveKeySpec{
	ui.CodeEnter: {0x0d, 0x1c, 0}, ui.CodeNumpadEnter: {0x0d, 0x1c, 1},
	ui.CodeEscape: {0x1b, 0x01, 0}, ui.CodeBackspace: {0x08, 0x0e, 0},
	ui.CodeTab: {0x09, 0x0f, 0}, ui.CodeSpace: {0x20, 0x39, 0},
	ui.CodeMinus: {0xbd, 0x0c, 0}, ui.CodeEqual: {0xbb, 0x0d, 0},
	ui.CodeBracketLeft: {0xdb, 0x1a, 0}, ui.CodeBracketRight: {0xdd, 0x1b, 0},
	ui.CodeBackslash: {0xdc, 0x2b, 0}, ui.CodeIntlBackslash: {0xe2, 0x56, 0},
	ui.CodeSemicolon: {0xba, 0x27, 0}, ui.CodeQuote: {0xde, 0x28, 0},
	ui.CodeBackquote: {0xc0, 0x29, 0}, ui.CodeComma: {0xbc, 0x33, 0},
	ui.CodePeriod: {0xbe, 0x34, 0}, ui.CodeSlash: {0xbf, 0x35, 0},
	ui.CodeCapsLock: {0x14, 0x3a, 0}, ui.CodeScrollLock: {0x91, 0x46, 0},
	ui.CodePrintScreen: {0x2c, 0, 0}, ui.CodePause: {0x13, 0, 0},
	ui.CodeInsert: {0x2d, 0x52, 1}, ui.CodeDelete: {0x2e, 0x53, 1},
	ui.CodeHome: {0x24, 0x47, 1}, ui.CodeEnd: {0x23, 0x4f, 1},
	ui.CodePageUp: {0x21, 0x49, 1}, ui.CodePageDown: {0x22, 0x51, 1},
	ui.CodeArrowLeft: {0x25, 0x4b, 1}, ui.CodeArrowUp: {0x26, 0x48, 1},
	ui.CodeArrowRight: {0x27, 0x4d, 1}, ui.CodeArrowDown: {0x28, 0x50, 1},
	ui.CodeNumLock: {0x90, 0x45, 1}, ui.CodeNumpadDivide: {0x6f, 0x35, 1},
	ui.CodeNumpadMultiply: {0x6a, 0x37, 0}, ui.CodeNumpadSubtract: {0x6d, 0x4a, 0},
	ui.CodeNumpadAdd: {0x6b, 0x4e, 0}, ui.CodeNumpadDecimal: {0x6e, 0x53, 0},
	ui.CodeControlLeft: {0xa2, 0x1d, 0}, ui.CodeControlRight: {0xa3, 0x1d, 1},
	ui.CodeShiftLeft: {0xa0, 0x2a, 0}, ui.CodeShiftRight: {0xa1, 0x36, 0},
	ui.CodeAltLeft: {0xa4, 0x38, 0}, ui.CodeAltRight: {0xa5, 0x38, 1},
	ui.CodeSuperLeft: {0x5b, 0x5b, 1}, ui.CodeSuperRight: {0x5c, 0x5c, 1},
	ui.CodeContextMenu: {0x5d, 0x5d, 1},
}
