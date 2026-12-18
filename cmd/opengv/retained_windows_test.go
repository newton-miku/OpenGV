package main

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"opengv/internal/desktopui"
)

// controllerWindow exposes the same explicit update boundary as desktopui.Update.
// User input goes through the real event handlers and never forces a refresh.
type controllerWindow struct {
	*ui.Tester
	ctx *ui.Context
}

func newControllerWindow(t *testing.T, view func(), width, height float32) *controllerWindow {
	t.Helper()
	w := &controllerWindow{}
	w.Tester = ui.NewTester(func() {
		w.ctx = ui.Current()
		view()
	}, width, height)
	t.Cleanup(w.Close)
	return w
}

func (w *controllerWindow) publish() {
	w.ctx.Post(desktopui.Refresh)
	w.Frame()
}
