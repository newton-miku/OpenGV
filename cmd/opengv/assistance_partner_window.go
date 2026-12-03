package main

import (
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"opengv/internal/desktopui"
)

// attachPartnerWindow installs a UI-thread launcher, not a connection. A
// MyGo child has its own content and close button and closes with its owner.
func attachPartnerWindow(main *mygo.Window, a *desktopui.App) {
	a.OpenAssistancePartner = func(f *desktopui.AssistancePartner) desktopui.PartnerWindow {
		w := createPartnerWindow(main, f, mygo.NewWindow)
		if w == nil || w.IsDestroyed() {
			return nil
		}
		w.OnClosed(func() {
			f.Closed()
			main.Invalidate()
		})
		return w
	}
	main.OnHide(a.DismissAssistancePartner) // Close-to-tray hides rather than destroys.
	main.OnClosed(a.DismissAssistancePartner)
}

// MyGo v0.10 reports native creation failure with a string panic. Convert
// only that SDK failure to nil, so the form clears its draft without logging
// backend details. Panics in setup, event handlers or application code are not
// window-unavailable results. This helper runs on the UI thread.
func createPartnerWindow(parent *mygo.Window, f *desktopui.AssistancePartner, create func(mygo.WindowOptions) *mygo.Window) (w *mygo.Window) {
	opts := mygo.WindowOptions{
		Parent: parent, Title: "OpenGV · 验证伙伴设备", UseContentSize: true,
		Width: 460, Height: 252, MinWidth: 440, MinHeight: 248,
		Content: ui.View(f.View),
	}
	defer func() {
		if r := recover(); r != nil {
			if msg, ok := r.(string); !ok || !strings.HasPrefix(msg, "mygo: cannot create window: ") {
				panic(r)
			}
			w = nil
		}
	}()
	return create(opts)
}
