package main

import (
	"context"
	"errors"
	"fmt"
	"image"
	"os"
	"os/exec"
	"testing"
	"time"
	"unsafe"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"golang.org/x/sys/windows"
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
		w := mygo.NewWindow(mygo.WindowOptions{Title: "OpenGV synthetic desktop", Hidden: true, Width: 440, Height: 320, Content: ui.View(func() { ui.Text("OpenGV test") })})
		a := newAppWorkspace(w, &desktopui.Session{PeerName: "离线测试"}, newLiveInputQueue(40))
		w.OnClosed(a.close)
		a.showPicker()
		items := []proto.AppWindow{{ID: 100, Title: "测试窗口 A", Width: 420, Height: 240}, {ID: 200, Title: "测试窗口 B", Width: 460, Height: 300}}
		a.receiveList(proto.AppWindowList{Native: true, Windows: items})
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
			a.showPicker()
			if a.view.Loading {
				a.receiveList(proto.AppWindowList{Native: true, Windows: items})
			}
			if err := checkNativeProxy(a, left); err != nil {
				result = err
				return
			}
			left.view.TogglePin()
			if !left.window.IsAlwaysOnTop() || right.window.IsAlwaysOnTop() {
				result = errors.New("pin was not local to the proxy")
				return
			}
			if len(a.view.Opened) != 2 || a.view.Opened[0].Frame != left.thumbnail || a.view.Opened[1].Frame != right.thumbnail {
				result = errors.New("picker does not have independent thumbnails")
				return
			}
			left.cancelPoll()
			a.present(proto.AppWindowFrame{WindowStream: left.WindowStream, Status: proto.WindowResizing}, nil)
			if !left.view.Surface.DisplayBusy || left.view.Surface.FrameWidth == 0 || left.view.Surface.Frame != nil || a.view.Opened[0].Frame == nil {
				result = errors.New("resize lost last pixels or allowed stale input")
				return
			}
			left.cancelPoll()
			a.present(proto.AppWindowFrame{WindowStream: left.WindowStream, Status: proto.WindowIdle}, nil)
			if !left.view.Surface.DisplayBusy || a.view.Opened[0].Status != "调整中…" {
				result = errors.New("idle let through input using the pre-resize geometry")
				return
			}
			left.cancelPoll()
			a.present(proto.AppWindowFrame{WindowStream: left.WindowStream, Status: proto.WindowMinimized}, nil)
			if a.view.Opened[0].Frame != nil || a.view.Opened[1].Frame == nil || !a.catalogItem(left.ID).Minimized || left.view.Surface.FrameWidth != 0 {
				result = errors.New("minimized proxy retained its last frame or cleared another preview")
				return
			}
			left.cancelPoll()
			a.present(proto.AppWindowFrame{WindowStream: left.WindowStream, Status: proto.WindowImage}, image.NewRGBA(image.Rect(0, 0, 420, 240)))
			if a.catalogItem(left.ID).Minimized || left.view.Surface.Status != "" || a.view.Opened[0].Frame == nil || left.view.Surface.DisplayBusy {
				result = errors.New("restored image retained a stale minimized or busy state")
				return
			}
			before := left.window.Bounds()
			right.window.Minimize()
			a.view.ToggleLayout()
			l, r := left.window.Bounds(), right.window.Bounds()
			if !a.view.Tiled || right.window.IsMinimized() || !a.picker.IsMinimized() || (l.X+l.Width > r.X+2 && l.Y+l.Height > r.Y+2) {
				result = fmt.Errorf("tile did not expose both windows: %v %v (%s)", l, r, a.view.Notice)
				return
			}
			a.showPicker()
			a.view.ToggleLayout()
			after := left.window.Bounds()
			if a.view.Tiled || !right.window.IsMinimized() || !left.window.IsAlwaysOnTop() || after != before {
				result = fmt.Errorf("placement not restored: %v -> %v; minimized=%v", before, after, right.window.IsMinimized())
				return
			}
			// Present while minimized to start the one-second timer. The real
			// restore/focus callbacks must request a frame on this UI turn.
			a.present(proto.AppWindowFrame{WindowStream: right.WindowStream, Status: proto.WindowIdle}, nil)
			for len(a.requests) > 0 {
				<-a.requests
			}
			a.view.Activate(right.WindowStream)
			pulls := 0
			for len(a.requests) > 0 {
				if q := <-a.requests; q.WindowStream == right.WindowStream && q.Op == proto.WindowPullNative {
					pulls++
				}
			}
			if right.window.IsMinimized() || right.timer != nil || pulls != 1 {
				result = fmt.Errorf("expected one immediate pull on restore, got %d", pulls)
				return
			}
			a.view.Close(proto.WindowStream{ID: left.ID, Stream: left.Stream + 1})
			if left.window.IsDestroyed() {
				result = errors.New("stale preview closed new generation")
				return
			}
			// Opening a third window must undo the old two-window layout.
			a.view.ToggleLayout()
			a.showPicker()
			if a.view.Loading {
				a.receiveList(proto.AppWindowList{Native: true, Windows: items})
			}
			a.open(proto.AppWindow{ID: 300, Title: "测试窗口 C", Width: 480, Height: 320})
			third := a.windows[300]
			if third == nil || len(a.view.Opened) != 3 || a.view.Tiled || left.window.Bounds() != before {
				result = errors.New("adding a third proxy kept a stale layout")
				return
			}
			a.open(proto.AppWindow{ID: 400, Title: "超过上限", Width: 480, Height: 320})
			if len(a.windows) != proto.MaxAppWindows {
				result = errors.New("proxy limit not enforced")
				return
			}
			if panes := appTileRects(mygo.Screen.DisplayMatching(a.picker.Bounds()).WorkArea, 3); panes != nil {
				third.window.Maximize()
				a.view.ToggleLayout()
				for i, p := range []*appProxy{left, right, third} {
					got, want := p.window.Bounds(), panes[i]
					// Allow rounding between physical pixels and DIPs at fractional scale.
					near := func(a, b int) bool { return a-b >= -2 && a-b <= 2 }
					if !a.view.Tiled || p.window.IsMaximized() || !near(got.X, want.X) || !near(got.Y, want.Y) || !near(got.Width, want.Width) || !near(got.Height, want.Height) {
						result = fmt.Errorf("three-window tile %d: got %v, want %v", i, got, want)
						return
					}
				}
				a.updateNative(third, &proto.NativeWindowInfo{Width: 560, Height: 280, DPI: 96})
				a.updateNative(third, &proto.NativeWindowInfo{Width: 500, Height: 250, DPI: 96})
				if !third.size.pending {
					result = errors.New("new geometry applied on top of a tiled pane")
					return
				}
				a.showPicker()
				a.view.ToggleLayout()
				if !third.window.IsMaximized() || !third.size.pending || left.window.Bounds() != before {
					result = errors.New("three-window layout lost maximized state or bounds")
					return
				}
				third.window.Unmaximize()
				if x, y := third.window.ContentSize(); third.size.pending || x != 500 || y != 250 {
					result = fmt.Errorf("restoring a pane lost the latest native size: %dx%d", x, y)
					return
				}
			}
			a.present(proto.AppWindowFrame{WindowStream: third.WindowStream, Status: proto.WindowGone}, nil)
			if !third.window.IsDestroyed() || third.video.active() || len(a.view.Opened) != 2 || w.IsDestroyed() {
				result = errors.New("remote close did not remove only its own local task")
				return
			}
			a.view.ToggleLayout()
			a.view.Close(left.WindowStream)
			if a.view.Tiled || len(a.view.Opened) != 1 || len(a.placements) != 0 {
				result = errors.New("close left stale placements")
				return
			}
			if len(a.windows) != 1 || right.window.IsDestroyed() || w.IsDestroyed() {
				result = errors.New("closing one proxy closed another window")
				return
			}
			a.present(proto.AppWindowFrame{WindowStream: right.WindowStream, Status: proto.WindowUnavailable}, nil)
			if right.video.active() || right.timer != nil || right.view.Surface.OnInput != nil || a.view.Opened[0].Frame != nil {
				result = errors.New("terminal failure retained a live route, input or preview")
				return
			}
			picker := a.picker
			w.Close()
			if !right.window.IsDestroyed() || !picker.IsDestroyed() || len(a.windows) != 0 || len(resizingProxies) != 0 {
				result = errors.New("desktop shutdown left a window alive")
				return
			}
			closes := map[proto.WindowStream]int{}
			for len(a.requests) > 0 {
				if q := <-a.requests; q.Op == proto.WindowClose {
					closes[q.WindowStream]++
				}
			}
			for _, p := range []*appProxy{left, right, third} {
				if closes[p.WindowStream] != 1 {
					result = fmt.Errorf("expected one close per stream, got %v", closes)
					return
				}
			}
			result = nil
		})
	})
	if err := mygo.App.Run(); err != nil {
		return err
	}
	return result
}

func TestAppWindowProxyBounds(t *testing.T) {
	area := mygo.Rectangle{X: -1920, Y: -300, Width: 1920, Height: 1040}
	for _, tc := range []struct{ source, want image.Point }{
		{image.Pt(160, 100), image.Pt(260, 163)},
		{image.Pt(200, 75), image.Pt(400, 150)},
		{image.Pt(500, 250), image.Pt(500, 250)},
		{image.Pt(3840, 2160), image.Pt(1778, 1000)},
		{image.Pt(100, 3000), image.Pt(260, 1000)},
	} {
		for _, c := range []image.Point{image.Pt(-920, 170), image.Pt(3000, 8000), image.Pt(-9000, -7000)} {
			got := proxyBounds(area, c, tc.source)
			if image.Pt(got.Width, got.Height) != tc.want || got.X < area.X || got.Y < area.Y ||
				got.X+got.Width > area.X+area.Width || got.Y+got.Height > area.Y+area.Height {
				t.Errorf("%v at %v: got %v, want %v inside %v", tc.source, c, got, tc.want, area)
			}
		}
	}
	small := mygo.Rectangle{X: -200, Y: 30, Width: 215, Height: 132}
	if got := proxyBounds(small, image.Point{}, image.Pt(300, 600)); got != small {
		t.Fatalf("minimum size overflow on small display: %v", got)
	}
}

func TestAppWindowTileGeometry(t *testing.T) {
	for _, area := range []mygo.Rectangle{{X: -1920, Y: 35, Width: 1920, Height: 1045}, {X: 1700, Y: -350, Width: 932, Height: 1581}, {Width: 819, Height: 1330}, {Width: 1450, Height: 498}} {
		for _, count := range []int{2, 3} {
			panes := appTileRects(area, count)
			if len(panes) != count {
				t.Fatalf("%v: missing layout for %d", area, count)
			}
			for i, r := range panes {
				if r.X < area.X || r.Y < area.Y || r.X+r.Width > area.X+area.Width || r.Y+r.Height > area.Y+area.Height || r.Width < 424 || r.Height < 260 {
					t.Fatalf("out of bounds: %v in %v", r, area)
				}
				for _, o := range panes[:i] {
					if r.X < o.X+o.Width && o.X < r.X+r.Width && r.Y < o.Y+o.Height && o.Y < r.Y+r.Height {
						t.Fatalf("overlap %v %v", r, o)
					}
				}
			}
		}
	}
	for _, n := range []int{0, 1, 2, 3, 4} {
		if appTileRects(mygo.Rectangle{Width: 640, Height: 480}, n) != nil {
			t.Fatal("insufficient space", n)
		}
	}
}

// Exercise the same subclass, icon and content-sizing API as a live proxy,
// but direct the messages only to this test's own synthetic window.
func checkNativeProxy(a *appWorkspace, p *appProxy) error {
	p.cancelPoll()
	n := &proto.NativeWindowInfo{Width: 720, Height: 360, DPI: 144, Title: "示例.txt\n- 记事本", Resizable: true, Icon: make([]byte, proto.AppIconEdge*proto.AppIconEdge*4)}
	a.updateNative(p, n)
	w, h := p.window.ContentSize()
	if w != 480 || h != 240 || !p.view.CanResize || p.window.Title() != "示例.txt - 记事本  ·  远程 — 离线测试" || a.view.Opened[0].Title != "示例.txt - 记事本" {
		return fmt.Errorf("native proxy: %dx%d title=%q resizable=%v", w, h, p.window.Title(), p.view.CanResize)
	}
	send := windows.NewLazySystemDLL("user32.dll").NewProc("SendMessageW")
	hwnd := p.window.NativeHandle()
	if icon, _, _ := send.Call(hwnd, 0x7f, 1, 0); icon == 0 {
		return errors.New("missing native icon")
	}
	// All callbacks above are synchronous on this UI thread, including the
	// initial open requests. A programmatic fit must not send a resize.
	for len(a.requests) != 0 {
		<-a.requests
	}
	a.pull(p)
	if q := <-a.requests; q.Op != proto.WindowPullNative || q.Width != 0 || q.Height != 0 {
		return fmt.Errorf("auto-size echoed to host: %v", q)
	}
	simulateDrag := func() (proto.AppWindowRequest, bool) {
		r := windows.Rect{Left: 10, Top: 10, Right: 910, Bottom: 270}
		send.Call(hwnd, 0x0214, 2, uintptr(unsafe.Pointer(&r))) // WMSZ_RIGHT
		p.window.SetContentSize(560, 300)
		send.Call(hwnd, 0x0232, 0, 0)
		p.window.SetContentSize(530, 260) // not part of the gesture
		a.pull(p)
		return (<-a.requests).AppWindowRequest, r.Bottom != 270
	}
	if q, constrained := simulateDrag(); constrained || q.Width != 560 || q.Height != 300 || q.WindowStream != p.WindowStream || !p.view.Surface.DisplayBusy {
		return fmt.Errorf("resize not relayed to correct proxy: %v", q)
	}
	b := p.window.ContentBounds()
	a.present(proto.AppWindowFrame{WindowStream: p.WindowStream, Status: proto.WindowIdle,
		Native: &proto.NativeWindowInfo{Width: 750, Height: 375, DPI: 144, Resizable: true}}, nil)
	p.cancelPoll()
	if !p.size.pending || p.view.Surface.DisplayBusy || p.window.ContentBounds() != b ||
		a.catalogItem(p.ID).Width != 750 || a.catalogItem(p.ID).Height != 375 {
		return errors.New("idle geometry was lost or fought an active border gesture")
	}
	p.size.lastGesture, p.size.lastSent = time.Time{}, time.Time{}
	a.pull(p)
	if q := <-a.requests; q.Width != 0 || q.Height != 0 || p.size.pending {
		return errors.New("deferred fit was lost or echoed")
	}
	if got := p.window.ContentBounds(); got.X != b.X || got.Y != b.Y || got.Width != 500 || got.Height != 250 {
		return fmt.Errorf("deferred fit shifted the anchor or lost the source aspect: %v -> %v", b, got)
	}
	p.view.LocalScaleOnly = true
	if q, constrained := simulateDrag(); !constrained || q.Width != 0 || q.Height != 0 || p.view.Surface.DisplayBusy {
		return errors.New("local-only scaling lost aspect or changed the remote app")
	}
	p.view.LocalScaleOnly = false
	return nil
}

func (a *appWorkspace) present(f proto.AppWindowFrame, pic *image.RGBA) {
	a.deliverApp(f, pic, func(apply func()) { apply() })
}
