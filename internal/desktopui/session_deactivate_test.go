package desktopui

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// Exercise real menu selection, not only our copy of the open flag: MyGo
// can otherwise execute the last highlighted item after an Alt-Tab.
func TestSessionDeactivateDismissesMenus(t *testing.T) {
	for _, mode := range []string{"normal", "hidden", "fullscreen"} {
		for _, menu := range []string{"控制中心", "全部显示屏", "连接信息"} {
			t.Run(mode+"/"+menu, func(t *testing.T) {
				f := newMouseFixture(t)
				w := f.w
				f.IsFullscreen = func() bool { return mode == "fullscreen" }
				f.controlBarHidden = mode == "hidden"
				f.Displays = []string{"one", "two", "three", "four", "five", "six"}
				calls := 0
				f.OnDisconnect = func() { calls++ }
				f.OnSelectDisplay = func(i int) { calls++ }
				w.SetWindowActive(true)
				w.refresh()
				w.ClickAt(ui.Point{X: 480, Y: 300})
				if !f.ControlBarVisible() {
					w.MoveTo(ui.Point{X: 480, Y: 1})
					w.Advance(titleDwell)
				}
				if err := w.Click(menu); err != nil {
					t.Fatal(err, w.Texts())
				}
				w.Key(0, ui.KeyEnd)
				if !f.menuOpen && !f.open && !f.displayMenu {
					t.Fatal("menu not open")
				}
				f.Deactivate()
				w.SetWindowActive(false)
				w.SetFocused(false)
				w.MoveTo(ui.Point{X: -1, Y: -1})
				w.Advance(time.Second)
				w.SetWindowActive(true)
				w.SetFocused(true)
				w.Key(0, ui.KeyEnter)
				if f.menuOpen || f.open || f.displayMenu || f.peekTitle || f.inputArmed || calls != 0 || f.controlBarHidden != (mode == "hidden") {
					t.Fatalf("stale %s command after activation: calls %d menu/connection/display/peek/armed %v/%v/%v/%v/%v", menu, calls, f.menuOpen, f.open, f.displayMenu, f.peekTitle, f.inputArmed)
				}
			})
		}
	}
}

func TestSessionFullscreenTransitions(t *testing.T) {
	f := newMouseFixture(t)
	w := f.w
	f.controlBarHidden = true
	full := false
	f.IsFullscreen = func() bool { return full }
	f.OnFullscreen = func() { full = !full }
	f.Window.ToggleMaximize = func() { t.Fatal("native maximize in full screen") }
	w.SetWindowActive(true)
	w.refresh()
	w.MoveTo(ui.Point{X: 480, Y: 12})
	w.Advance(titleDwell)
	w.MoveTo(ui.Point{X: 660, Y: 21})
	if !f.peekTitle {
		t.Fatal("no initial recall")
	}
	w.Key(ui.Ctrl|ui.Alt, ui.KeyF)
	w.Resize(1600, 900)
	w.Frame()
	if !full || f.peekTitle || w.HasText("控制中心") {
		t.Fatal("stale title on enter")
	}
	w.MoveTo(ui.Point{X: 800, Y: 1})
	w.Advance(titleDwell - hoverFrameTime - 10*time.Millisecond)
	w.Key(ui.Ctrl|ui.Alt, ui.KeyF)
	w.Resize(960, 640)
	w.MoveTo(ui.Point{X: 480, Y: 12})
	w.Advance(20 * time.Millisecond)
	if full || f.peekTitle || !f.controlBarHidden {
		t.Fatal("stale dwell on exit")
	}
	w.MoveTo(ui.Point{X: 480, Y: 290})
	w.Key(ui.Ctrl|ui.Alt, ui.KeyF)
	w.MoveTo(ui.Point{X: 480, Y: 1})
	w.Advance(titleDwell)
	if w.HasText("最大化") || w.HasText("还原") {
		t.Fatal("full screen offered maximize")
	}
	if err := w.Click("退出全屏"); err != nil {
		t.Fatal(err, w.Texts())
	}
	if full || f.peekTitle || !f.controlBarHidden {
		t.Fatal("did not exit cleanly")
	}
}
