package main

import (
	"reflect"
	"testing"

	"opengv/internal/desktopui"
)

// Every --tool value resolves to the presenter method that opens its window, so
// file transfer is reachable exactly like terminal and port map.
func TestToolOpenerResolvesEverySessionTool(t *testing.T) {
	p := &livePresenter{}
	for _, tc := range []struct {
		tool string
		want func()
	}{
		{desktopui.DeviceToolTerminal, p.openTerminal},
		{desktopui.DeviceToolPortMap, p.openPortMap},
		{desktopui.DeviceToolFiles, p.openFileTransfer},
	} {
		got := p.toolOpener(tc.tool)
		if got == nil || reflect.ValueOf(got).Pointer() != reflect.ValueOf(tc.want).Pointer() {
			t.Errorf("%s resolved to the wrong window opener", tc.tool)
		}
	}
	if p.toolOpener("shell") != nil {
		t.Error("an unknown tool resolved to an opener")
	}
}

// scheduleTool queues the opener on the UI thread instead of opening the window
// on the worker goroutine.
func TestScheduleToolQueuesTheFileTransferWindow(t *testing.T) {
	queued := 0
	p := &livePresenter{schedule: func(func()) { queued++ }}
	p.scheduleTool(desktopui.DeviceToolFiles)
	if queued != 1 {
		t.Fatalf("queued %d updates, want 1", queued)
	}
}
