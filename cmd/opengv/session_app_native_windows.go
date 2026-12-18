package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"time"

	"github.com/egoist/mygo"
	"golang.org/x/sys/windows"
	"opengv/internal/desktopui"
	"opengv/internal/proto"
)

// Only a real border gesture in this process can generate a resize hint. In
// particular, SetContentBounds, Windows DPI changes, tiling, maximizing and
// resizing in response to a new frame must not feed back into the host.
const proxyResizeID = 2

var proxyResizeCallback = windows.NewCallback(proxyResizeMessage)
var resizingProxies = map[uintptr]*appProxy{} // accessed on the MyGo UI thread

type proxySize struct {
	logical               image.Point
	lastGesture, lastSent time.Time
	dragging, changed     bool
}

func (p *appProxy) trackResize() {
	h := p.window.NativeHandle()
	if h == 0 || mainSetSubclass.Find() != nil || mainNextSubclass.Find() != nil || mainDelSubclass.Find() != nil {
		return
	}
	if ok, _, _ := mainSetSubclass.Call(h, proxyResizeCallback, proxyResizeID, proxyResizeCallback); ok != 0 {
		resizingProxies[h] = p
	}
}

func proxyResizeMessage(hwnd, message, wParam, lParam, subclassID, data uintptr) uintptr {
	if p := resizingProxies[hwnd]; p != nil {
		switch message {
		case 0x0214: // WM_SIZING, not WM_MOVING
			p.resizeGesture(true)
		case 0x0232: // WM_EXITSIZEMOVE, include the final settled size
			p.resizeGesture(false)
		case fixedMainNCDestroy:
			delete(resizingProxies, hwnd)
			mainDelSubclass.Call(hwnd, data, subclassID)
		}
	}
	result, _, _ := mainNextSubclass.Call(hwnd, message, wParam, lParam)
	return result
}

func (p *appProxy) resizeGesture(dragging bool) {
	if !dragging && !p.size.dragging {
		return // moving without resizing
	}
	p.video.interrupt()
	p.size.dragging, p.size.changed = dragging, true
	p.size.lastGesture = time.Now()
}

// Piggyback at most one size on a pull. The final size survives throttling;
// closing or minimizing before the next pull cannot send a deferred resize.
func (a *appWorkspace) pull(p *appProxy) {
	if a.closed || a.windows[p.ID] != p || p.view.Surface.Ended || p.video != nil && !p.video.active() {
		return
	}
	q := proto.AppWindowRequest{WindowStream: p.WindowStream, Op: proto.WindowPull}
	if p.native {
		q.Op = proto.WindowPullNative
		if p.size.changed && !p.view.Surface.DisplayBusy && time.Since(p.size.lastSent) >= 160*time.Millisecond {
			p.size.changed = false
			if p.view.CanResize && !p.view.LocalScaleOnly && !a.view.Tiled && p.view.Surface.FrameWidth > 0 && p.view.Surface.FrameHeight > 0 && !p.window.IsMinimized() && !p.window.IsMaximized() {
				w, h := p.window.ContentSize()
				if w >= 160 && w <= 8192 && h >= 100 && h <= 8192 {
					p.view.Surface.ResetInput()
					desktopui.Invalidate(p.window)
					q.Width, q.Height = uint16(w), uint16(h)
					p.size.lastSent = time.Now()
				}
			}
		}
	}
	a.configureAppPoll(p, q, p.window)
	a.send(q)
}

// A background proxy can have a successful Present without ever having
// focused and parked the desktop. Let it poll independently too.
func (a *appWorkspace) configureAppPoll(p *appProxy, q proto.AppWindowRequest, w appWindowActivity) {
	v, s := p.video, &p.view.Surface
	if v == nil || !v.wasPresented() || s.Ended || s.DisplayBusy || s.FrameWidth <= 0 || s.FrameHeight <= 0 ||
		q.Width != 0 || q.Height != 0 || p.size.changed || p.size.dragging {
		v.interrupt()
		return
	}
	var previewAt time.Time
	if a.picker != nil && a.picker.IsVisible() && !a.picker.IsMinimized() {
		previewAt = p.previewed.Add(time.Second)
	}
	v.configure(image.Pt(s.FrameWidth, s.FrameHeight), p.view.InputBlocked, appPollDelay(w), previewAt, func() {
		if current, _ := a.videos.Load(q.WindowStream); current == v {
			a.enqueue(q)
		}
	})
}

// The remote app owns the entire client area. Preserve its logical size on
// different-DPI displays, reducing it only when it won't fit the work area.
func proxyBounds(area mygo.Rectangle, center, size image.Point) mygo.Rectangle {
	width, height := max(260, area.Width-40), max(150, area.Height-40)
	ratio := min(1.0, float64(width)/float64(max(1, size.X)), float64(height)/float64(max(1, size.Y)))
	w, h := max(260, int(float64(size.X)*ratio+0.5)), max(150, int(float64(size.Y)*ratio+0.5))
	return mygo.Rectangle{Width: w, Height: h,
		X: max(area.X+10, min(center.X-w/2, area.X+area.Width-w-10)),
		Y: max(area.Y+10, min(center.Y-h/2, area.Y+area.Height-h-10))}
}

func (a *appWorkspace) updateNative(p *appProxy, n *proto.NativeWindowInfo) {
	if !p.native || n == nil {
		return
	}
	p.view.UpdateInputHints(n)
	if title := livePeerText(n.Title, 200); title != "" {
		p.window.SetTitle(a.title(title))
		if row := a.preview(p.WindowStream); row != nil {
			row.Title = title
		}
		for i := range a.view.Windows {
			if a.view.Windows[i].ID == p.ID {
				a.view.Windows[i].Title = title
				break
			}
		}
		a.invalidatePicker()
	}
	if icon := proxyIcon(n.Icon); icon != nil {
		_ = p.window.SetIcon(icon)
	}
	p.view.CanResize = n.Resizable && resizingProxies[p.window.NativeHandle()] == p
	logical := image.Pt((n.Width*96+n.DPI/2)/n.DPI, (n.Height*96+n.DPI/2)/n.DPI)
	old := p.size.logical
	p.size.logical = logical
	if old == logical || p.view.LocalScaleOnly || a.view.Tiled || p.size.dragging || time.Since(p.size.lastGesture) < time.Second || p.window.IsMaximized() || p.window.IsMinimized() {
		return
	}
	b := p.window.ContentBounds()
	area := mygo.Screen.DisplayMatching(b).WorkArea
	center := image.Pt(b.X+b.Width/2, b.Y+b.Height/2)
	if old.X != 0 {
		center = image.Pt(b.X+logical.X/2, b.Y+logical.Y/2)
	}
	p.window.SetContentBounds(proxyBounds(area, center, logical))
}

// Distinguish a remote task from the same app running locally. Never install
// a received icon file in the shell: encode a small, fixed-size bitmap here.
func proxyIcon(raw []byte) []byte {
	const edge = proto.AppIconEdge
	if len(raw) != edge*edge*4 {
		return nil
	}
	pic := image.NewRGBA(image.Rect(0, 0, edge, edge))
	copy(pic.Pix, raw)
	for y := 18; y < 32; y++ {
		for x := 18; x < 32; x++ {
			if (2*x-49)*(2*x-49)+(2*y-49)*(2*y-49) > 196 {
				continue
			}
			c := color.RGBA{0x26, 0x69, 0xed, 255}
			if (x >= 22 && x <= 28 && (y == 21 || y == 22)) || (y >= 21 && y <= 27 && (x == 27 || x == 28)) || (x >= 21 && x <= 27 && x+y >= 48 && x+y <= 50) {
				c = color.RGBA{255, 255, 255, 255}
			}
			pic.SetRGBA(x, y, c)
		}
	}
	var out bytes.Buffer
	if png.Encode(&out, pic) != nil {
		return nil
	}
	return out.Bytes()
}
