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
	source, logical, final image.Point
	lastGesture, lastSent  time.Time
	dragging, changed      bool
	pending, centered      bool
	awaiting               bool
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
	if p.view.Surface.Ended || !dragging && !p.size.dragging {
		return // moving without resizing
	}
	if dragging && !p.size.dragging {
		p.size.final = image.Point{}
		p.view.Surface.ResetInput()
		p.updateAspect()
		if !p.view.CanResize || p.view.LocalScaleOnly {
			p.size.pending = false // a local drag supersedes a deferred auto-fit
		}
	}
	if !dragging && p.window != nil {
		// A throttled final pull can run after a DPI or programmatic
		// bounds change. Only relay the size the user actually chose.
		p.size.final = image.Pt(p.window.ContentSize())
	}
	p.video.interrupt()
	p.size.dragging, p.size.changed = dragging, true
	p.size.lastGesture = time.Now()
}

func (p *appProxy) cancelResize() {
	p.size.dragging, p.size.changed = false, false
	p.size.final = image.Point{}
	p.size.lastGesture = time.Time{}
	p.view.Surface.ResetInput()
}

// Fixed-size apps and local zoom should resize like an image. A synchronised
// border drag is different: the remote app may reflow at any aspect ratio.
func (p *appProxy) updateAspect() {
	if p.window == nil {
		return
	}
	var ratio float64
	size := p.size.source
	if size.X > 0 && size.Y > 0 && (!p.view.CanResize || p.view.LocalScaleOnly) {
		area := mygo.Screen.DisplayMatching(p.window.ContentBounds()).WorkArea
		ratio = float64(size.X) / float64(size.Y)
		if ratio*150 > float64(area.Width) || 260/ratio > float64(area.Height) {
			ratio = 0 // minimum controls would force the other edge off screen
		}
	}
	p.window.SetAspectRatio(ratio)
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
		a.applyNativeSize(p)
		if p.size.changed && !p.view.Surface.DisplayBusy && time.Since(p.size.lastSent) >= 160*time.Millisecond {
			p.size.changed = false
			if p.window != nil && p.view.CanResize && !p.view.LocalScaleOnly && !a.view.Tiled && p.view.Surface.FrameWidth > 0 && p.view.Surface.FrameHeight > 0 && !p.window.IsMinimized() && !p.window.IsMaximized() {
				w, h := p.size.final.X, p.size.final.Y
				if p.size.dragging {
					w, h = p.window.ContentSize()
				}
				if w >= 160 && w <= 8192 && h >= 100 && h <= 8192 {
					p.view.Surface.ResetInput()
					p.size.awaiting, p.view.Surface.DisplayBusy = true, true
					desktopui.Invalidate(p.window)
					q.Width, q.Height = uint16(w), uint16(h)
					p.size.lastSent = time.Now()
					p.size.pending = p.size.logical.X > 0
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
		q.Width != 0 || q.Height != 0 || p.size.changed || p.size.dragging ||
		p.size.pending && !a.view.Tiled && !p.view.LocalScaleOnly && (p.window == nil || !w.IsMinimized() && !p.window.IsMaximized()) {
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
	width := max(1, min(area.Width, max(260, area.Width-40)))
	height := max(1, min(area.Height, max(150, area.Height-40)))
	x, y := float64(max(1, size.X)), float64(max(1, size.Y))
	// Scale up both axes together as well as down. If no aspect-preserving
	// solution fits, prefer a visible, letterboxed surface to an offscreen one.
	scale := min(max(1, 260/x, 150/y), float64(width)/x, float64(height)/y)
	w, h := min(width, max(260, int(x*scale+0.5))), min(height, max(150, int(y*scale+0.5)))
	return placeProxy(area, mygo.Rectangle{X: center.X - w/2, Y: center.Y - h/2, Width: w, Height: h})
}

func placeProxy(area, b mygo.Rectangle) mygo.Rectangle {
	dx := min(10, max(0, area.Width-b.Width)/2)
	dy := min(10, max(0, area.Height-b.Height)/2)
	b.X = max(area.X+dx, min(b.X, area.X+area.Width-b.Width-dx))
	b.Y = max(area.Y+dy, min(b.Y, area.Y+area.Height-b.Height-dy))
	return b
}

func (a *appWorkspace) updateNative(p *appProxy, n *proto.NativeWindowInfo) {
	if !p.native || p.window == nil || n == nil || n.Width <= 0 || n.Height <= 0 || n.DPI <= 0 {
		return
	}
	source := image.Pt(n.Width, n.Height)
	changed := source != p.size.source
	if changed {
		p.view.Surface.ResetInput()
		p.size.source = source
	}
	p.view.UpdateInputHints(n)
	if title := livePeerText(n.Title, 200); title != "" {
		p.window.SetTitle(a.title(title))
		if row := a.preview(p.WindowStream); row != nil {
			row.Title = title
		}
		if item := a.catalogItem(p.ID); item != nil {
			item.Title = title
		}
		a.invalidatePicker()
	}
	if item := a.catalogItem(p.ID); item != nil && (item.Width != n.Width || item.Height != n.Height) {
		item.Width, item.Height = n.Width, n.Height
		a.invalidatePicker()
	}
	if icon := proxyIcon(n.Icon); icon != nil {
		_ = p.window.SetIcon(icon)
	}
	canResize := n.Resizable && resizingProxies[p.window.NativeHandle()] == p
	if changed || p.view.CanResize != canResize {
		p.view.CanResize = canResize
		p.updateAspect()
	}
	logical := image.Pt(max(1, (n.Width*96+n.DPI/2)/n.DPI), max(1, (n.Height*96+n.DPI/2)/n.DPI))
	if p.size.logical != logical {
		p.size.logical, p.size.pending = logical, !p.view.LocalScaleOnly
	}
	a.applyNativeSize(p)
}

// Geometry metadata is sent only on change. Remember the latest size while
// maximized, tiled or dragging; a static app may only return idle from now on.
func (a *appWorkspace) applyNativeSize(p *appProxy) {
	if !p.size.pending || p.window == nil || p.view.Surface.Ended || p.view.Surface.DisplayBusy || p.view.LocalScaleOnly ||
		a.view.Tiled || p.size.changed || p.size.dragging || time.Since(p.size.lastGesture) < time.Second ||
		time.Since(p.size.lastSent) < 160*time.Millisecond || p.window.IsMaximized() || p.window.IsMinimized() {
		return
	}
	b := p.window.ContentBounds()
	area := mygo.Screen.DisplayMatching(b).WorkArea
	center := image.Pt(b.X+b.Width/2, b.Y+b.Height/2)
	next := proxyBounds(area, center, p.size.logical)
	if p.size.centered {
		next.X, next.Y = b.X, b.Y
		next = placeProxy(area, next)
	}
	p.size.pending, p.size.centered = false, true
	if b != next {
		p.view.Surface.ResetInput()
		p.window.SetContentBounds(next)
	}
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
