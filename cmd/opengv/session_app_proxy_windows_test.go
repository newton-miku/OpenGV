package main

import (
	"context"
	"errors"
	"image"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"opengv/internal/desktopui"
	"opengv/internal/proto"
	"opengv/internal/winapi"
)

// Only synthetic pixels and test-owned windows; no host, discovery or input.
func TestAppWindowNativeProxies(t *testing.T) {
	if os.Getenv("OGV_TEST_APP_WINDOW") != "1" {
		t.Skip("requires an interactive Windows desktop")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	child := exec.CommandContext(ctx, exe, "-test.run=^$")
	child.Dir = t.TempDir()
	child.Env = append(os.Environ(), "OGV_APP_PROXY_FIXTURE=1")
	if out, err := child.CombinedOutput(); err != nil {
		t.Fatalf("native proxies: %v\n%s", err, out)
	}
}

func runAppProxyFixture() error {
	result := errors.New("native proxy fixture did not complete")
	mygo.App.WhenReady(func() {
		w := mygo.NewWindow(mygo.WindowOptions{Title: "OpenGV synthetic desktop", Hidden: true, Width: 440, Height: 320, Content: ui.View(func(c *ui.Context) { ui.Text(c, "OpenGV test") })})
		a := newAppWorkspace(w, &desktopui.Session{PeerName: "离线测试"}, newLiveInputQueue(40))
		w.OnClosed(a.close)
		a.showPicker()
		items := []proto.AppWindow{{ID: 100, Title: "测试窗口 A", Width: 420, Height: 240}, {ID: 200, Title: "测试窗口 B", Width: 460, Height: 300}}
		a.receiveList(proto.AppWindowList{Windows: items})
		a.open(items[0])
		a.open(items[1])
		a.open(items[0])
		left, right := a.windows[100], a.windows[200]
		for _, p := range a.windows {
			a.present(proto.AppWindowFrame{WindowStream: p.WindowStream, Status: proto.WindowImage}, image.NewRGBA(image.Rect(0, 0, 420, 240)))
		}
		w.Update(func() {
			defer mygo.App.Quit()
			defer w.Close()
			if len(a.windows) != 2 || left.window.NativeHandle() == 0 || left.window.NativeHandle() == right.window.NativeHandle() || !left.window.IsVisible() || !right.window.IsVisible() {
				result = errors.New("expected two visible native proxies")
				return
			}
			if !winapi.SetProxyTaskbarGroup(left.window.NativeHandle(), left.Stream) {
				result = errors.New("taskbar group rejected")
				return
			}
			left.view.TogglePin()
			if !left.window.IsAlwaysOnTop() || right.window.IsAlwaysOnTop() {
				result = errors.New("pin was not local to the proxy")
				return
			}
			left.window.Close()
			if len(a.windows) != 1 || right.window.IsDestroyed() || w.IsDestroyed() {
				result = errors.New("closing one proxy closed another window")
				return
			}
			picker := a.picker
			w.Close()
			if !right.window.IsDestroyed() || !picker.IsDestroyed() || len(a.windows) != 0 {
				result = errors.New("desktop shutdown left a window alive")
				return
			}
			result = nil
		})
	})
	if err := mygo.App.Run(); err != nil {
		return err
	}
	return result
}
