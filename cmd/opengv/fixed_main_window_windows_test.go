package main

import "testing"

func TestFixedMainWindowSystemCommands(t *testing.T) {
	for _, tc := range []struct {
		message, command uintptr
		blocks           bool
	}{
		{fixedMainSysCommand, fixedMainMaximize, true},
		{fixedMainSysCommand, fixedMainMaximize | 7, true},
		{fixedMainSysCommand, fixedMainSize | 4, true},
		{fixedMainSysCommand, 0xf010, false}, // SC_MOVE
		{fixedMainSysCommand, 0xf020, false}, // SC_MINIMIZE
		{fixedMainSysCommand, 0xf120, false}, // SC_RESTORE
		{fixedMainSysCommand, 0xf060, false}, // SC_CLOSE
		{0x02e0, fixedMainMaximize, false},   // WM_DPICHANGED is not a command
	} {
		if got := blocksFixedMainCommand(tc.message, tc.command); got != tc.blocks {
			t.Errorf("message=%#x command=%#x: got %t, want %t", tc.message, tc.command, got, tc.blocks)
		}
	}
}
