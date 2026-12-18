package main

import (
	_ "embed"
	"encoding/json"
	"log"
	"os"
	"runtime"
	"time"

	"github.com/egoist/mygo"

	"opengv/internal/desktopui"
)

//go:embed tray_icon.png
var trayIconPNG []byte

type trayIcon interface {
	Bounds() mygo.Rectangle
	Destroy()
}

// Windows registers MyGo's tray asynchronously. In the enhanced build
// consult the result, not the icon's position: an overflow icon has no
// bounds when the flyout is closed. Ordinary builds can only prove the
// positive case using Bounds, so err on the side of a reachable window.
func windowsTrayRegistered(icon trayIcon) bool {
	if status, ok := icon.(interface{ OpenGVTrayRegistered() bool }); ok {
		return status.OpenGVTrayRegistered()
	}
	b := icon.Bounds()
	return b.Width > 0 && b.Height > 0
}

type mainCloseAction uint8

const (
	closeNormally mainCloseAction = iota
	minimizeToTaskbar
	hideToTray
)

type residentTray struct {
	tray trayIcon
	// Called only on the main thread. Both exit menus must bypass OnClose.
	quitting bool
}

func (t *residentTray) quit() {
	if t != nil {
		t.quitting = true
	}
	mygo.App.Quit()
}

func (t *residentTray) closeAction() mainCloseAction {
	if t == nil || t.quitting || t.tray == nil {
		return closeNormally
	}
	if runtime.GOOS == "windows" && !windowsTrayRegistered(t.tray) {
		return minimizeToTaskbar
	}
	return hideToTray
}

// Listen even without a tray icon. These events cover close-to-tray, the
// taskbar fallback, the title bar and native minimize commands alike.
func bindMainWindowPrivacy(w interface {
	OnHide(func()) func()
	OnMinimize(func()) func()
	Invalidate()
}, app *desktopui.App) {
	mask := func() {
		app.HideSensitiveDisplays()
		if win, ok := w.(*mygo.Window); ok {
			desktopui.Invalidate(win)
		} else {
			w.Invalidate()
		}
	}
	w.OnHide(mask)
	w.OnMinimize(mask)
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

// A synchronous creation error leaves normal window close intact.
func newResidentTray(w *mygo.Window, app *desktopui.App) *residentTray {
	t := &residentTray{}
	show := func() { revealMainWindow(w) }
	menu := mygo.NewMenu([]*mygo.MenuItem{
		{Label: "打开主界面", Click: func(*mygo.MenuItem, *mygo.Window) { show() }},
		{Label: "远控选项", Click: func(*mygo.MenuItem, *mygo.Window) {
			desktopui.Update(w, func() { app.ShowSettings() })
			show()
		}},
		mygo.Separator(),
		{Label: "退出", Click: func(*mygo.MenuItem, *mygo.Window) { t.quit() }},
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
		switch t.closeAction() {
		case minimizeToTaskbar:
			e.PreventDefault()
			w.Minimize()
		case hideToTray:
			e.PreventDefault()
			w.Hide()
		}
	})
	return t
}

// Only run when OGV_SMOKE_TRAY names a report path. Check the actual
// registration decision and native window state separately.
func smokeResidentTray(w *mygo.Window, t *residentTray, out string) {
	time.Sleep(1500 * time.Millisecond)
	decision := make(chan mainCloseAction, 1)
	desktopui.Update(w, func() {
		decision <- t.closeAction()
		w.Close()
	})
	action := <-decision
	time.Sleep(700 * time.Millisecond)
	report := struct {
		Tray      bool `json:"tray"`
		Hidden    bool `json:"hidden"`
		Minimized bool `json:"minimized"`
		Alive     bool `json:"alive"`
	}{Tray: action == hideToTray, Hidden: !w.IsVisible(), Minimized: w.IsMinimized(), Alive: !w.IsDestroyed()}
	b, err := json.Marshal(report)
	if err == nil {
		err = os.WriteFile(out, b, 0o600)
	}
	if err != nil {
		log.Printf("托盘自检报告写入失败：%v", err)
	}
	w.Update(t.quit)
}

func (t *residentTray) destroy() {
	if t != nil && t.tray != nil {
		t.tray.Destroy()
	}
}
