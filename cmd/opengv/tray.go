package main

import (
	_ "embed"
	"encoding/json"
	"log"
	"os"
	"time"

	"github.com/egoist/mygo"

	"opengv/internal/desktopui"
)

//go:embed tray_icon.png
var trayIconPNG []byte

// residentTray keeps the client running after its window is closed, as the
// original client does: the icon reopens the window, offers the remote-control
// options, and is the only way out once the window is hidden.
type residentTray struct {
	tray *mygo.Tray
	// quitting is read and written on the main thread only: the close request
	// the tray's 退出 item starts must reach the window unmodified.
	quitting bool
}

// Hidden and minimized are independent states. Setting foreground alone
// cannot bring back a window hidden by the close-to-tray handler.
func revealMainWindow(w *mygo.Window) {
	if w.IsMinimized() {
		w.Restore()
	}
	w.Show()
	w.Focus()
}

// newResidentTray adds the notification-area icon and turns a window close into
// a hide. A platform that gives the process no icon returns nil, so a missing
// tray never leaves the user without a way to close the window.
func newResidentTray(w *mygo.Window, app *desktopui.App) *residentTray {
	t := &residentTray{}
	show := func() { revealMainWindow(w) }
	menu := mygo.NewMenu([]*mygo.MenuItem{
		{Label: "打开主界面", Click: func(*mygo.MenuItem, *mygo.Window) { show() }},
		{Label: "远控选项", Click: func(*mygo.MenuItem, *mygo.Window) {
			w.Update(func() { app.ShowSettings() })
			show()
		}},
		mygo.Separator(),
		{Label: "退出", Click: func(*mygo.MenuItem, *mygo.Window) {
			t.quitting = true
			mygo.App.Quit()
		}},
	})
	tray, err := mygo.NewTray(mygo.TrayOptions{
		ID:      "opengv-client",
		Icon:    trayIconPNG,
		ToolTip: "OpenGV 远程",
		Menu:    menu,
	})
	if err != nil {
		log.Printf("托盘图标不可用，关闭窗口将直接退出：%v", err)
		return nil
	}
	t.tray = tray
	tray.OnClick(show)
	w.OnClose(func(e *mygo.CloseEvent) {
		if t.quitting {
			return
		}
		e.PreventDefault()
		w.Hide()
	})
	return t
}

// destroy removes the icon; it runs once the event loop has stopped.
// smokeResidentTray exercises the close-to-tray path from inside the running app:
// a normal close must hide the window instead of ending the process. It only runs
// when OGV_SMOKE_TRAY names a report path (tools/smoke_tray_resident.ps1).
func smokeResidentTray(w *mygo.Window, t *residentTray, out string) {
	time.Sleep(1500 * time.Millisecond)
	w.Update(func() { w.Close() })
	time.Sleep(700 * time.Millisecond)
	report := struct {
		Tray   bool `json:"tray"`
		Hidden bool `json:"hidden"`
		Alive  bool `json:"alive"`
	}{Tray: t != nil, Hidden: !w.IsVisible(), Alive: true}
	b, err := json.Marshal(report)
	if err == nil {
		err = os.WriteFile(out, b, 0o600)
	}
	if err != nil {
		log.Printf("托盘自检报告写入失败：%v", err)
	}
	w.Update(func() {
		if t != nil {
			t.quitting = true
		}
	})
	mygo.App.Quit()
}

func (t *residentTray) destroy() {
	if t != nil && t.tray != nil {
		t.tray.Destroy()
	}
}
