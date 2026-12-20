package desktopui

import (
	"testing"

	"opengv/internal/shortcut"
)

func TestSessionResizeKeepsInputButBlocksDisplaySwitch(t *testing.T) {
	s := sampleSession()
	s.Frame, s.FrameWidth, s.FrameHeight = sampleWindowFrame(false), 1080, 792
	s.Displays, s.DisplayIndex = []string{"A", "B"}, 0
	s.inputArmed, s.StreamChanging = true, true
	s.OnInput = func(SessionInput) bool { return true }
	displays, releases := 0, 0
	s.OnSelectDisplay = func(int) { displays++ }
	s.OnSwitchDisplay = func() { displays++ }
	s.OnInputReset = func() { releases++ }
	s.chooseDisplay(1)
	if !s.inputAvailable() || !s.inputArmed || releases != 0 || displays != 0 || s.controlCommand(shortcut.NextDisplay) != nil {
		t.Fatal("stream-only resize reset input or allowed a second transition")
	}
	s.StreamChanging = false
	s.chooseDisplay(1)
	if releases != 1 || s.inputArmed || displays != 1 {
		t.Fatal("physical display change lost the input barrier")
	}
}
