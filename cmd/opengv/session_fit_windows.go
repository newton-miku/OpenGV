package main

import (
	"math"

	"github.com/egoist/mygo"

	"opengv/internal/desktopui"
)

// UseContentSize requests a client size, including the custom title bar.
const sessionInitialWidth, sessionInitialHeight = 1280, 720

// Keep native resizing and both fits on the same outer DIP limits.
const sessionMinWidth, sessionMinHeight = 480, 300

// showInitialSessionWindow runs once on the UI thread, before any video is needed.
func showInitialSessionWindow(w *mygo.Window, s *desktopui.Session) {
	if w.IsDestroyed() || w.IsVisible() {
		return
	}
	if !w.IsMinimized() && !w.IsMaximized() && !w.IsFullScreen() {
		outer := w.Bounds()
		work := mygo.Screen.DisplayMatching(outer).WorkArea
		if target, ok := sessionInitialBounds(outer, w.ContentBounds(), work, s.ControlBarVisible()); ok {
			w.SetBounds(target)
		}
	}
	w.Show()
}

// Only shrink an oversized default window. MyGo centers its requested outer
// frame in pixels, then rounds the work area and window independently to DIPs.
// A different position can be a restored placement, even on a small display.
func sessionInitialBounds(outer, content, work mygo.Rectangle, barVisible bool) (mygo.Rectangle, bool) {
	if !validSessionAxis(work.X, work.Width, 1) || !validSessionAxis(work.Y, work.Height, 1) ||
		!validSessionAxis(outer.X, outer.Width, sessionMinWidth) || !validSessionAxis(outer.Y, outer.Height, sessionMinHeight) {
		return mygo.Rectangle{}, false
	}
	if outer.X >= work.X && outer.Y >= work.Y &&
		outer.X+outer.Width <= work.X+work.Width && outer.Y+outer.Height <= work.Y+work.Height {
		return mygo.Rectangle{}, false
	}
	// Windows can cap the size without changing the requested top left.
	// A smaller window with room to spare, or a larger one, isn't our default.
	initialAxis := func(origin, span, pos, size, client, want int) bool {
		if client <= 0 || client > want || (client < want && size < span) {
			return false
		}
		requested := want + (size - client)
		delta := pos - (origin + (span-requested)/2)
		return delta >= -1 && delta <= 1
	}
	if !initialAxis(work.X, work.Width, outer.X, outer.Width, content.Width, sessionInitialWidth) ||
		!initialAxis(work.Y, work.Height, outer.Y, outer.Height, content.Height, sessionInitialHeight) {
		return mygo.Rectangle{}, false
	}

	// Leave room for rounding the origin and size back to pixels. Never grow
	// the other axis. Below the native minimum, keep the top left reachable.
	const edge = 2
	limit := mygo.Rectangle{
		Width:  max(sessionMinWidth, min(outer.Width, work.Width-2*edge)),
		Height: max(sessionMinHeight, min(outer.Height, work.Height-2*edge)),
	}
	// With no stream yet, use 16:9 for the video below the fixed-height bar.
	target, ok := sessionFitBounds(outer, content, limit, sessionInitialWidth, sessionInitialHeight, barVisible)
	if ok {
		target.X = work.X + max(0, work.Width-target.Width)/2
		target.Y = work.Y + max(0, work.Height-target.Height)/2
	}
	return target, ok
}

func validSessionAxis(origin, size, minimum int) bool {
	return size >= minimum && size <= math.MaxInt32 && origin >= math.MinInt32 && origin <= math.MaxInt32-size
}

// fitSessionWindow is a one-shot UI-thread action, not a resize constraint.
func fitSessionWindow(w *mygo.Window, s *desktopui.Session) {
	if w == nil || s == nil || s.Ended || s.DisplayBusy || (!s.NativeVideo && s.Frame == nil) || s.FrameWidth <= 0 || s.FrameHeight <= 0 {
		return
	}
	if w.IsDestroyed() || !w.IsVisible() || w.IsMinimized() || w.IsMaximized() ||
		w.IsFullScreen() || !w.IsResizable() || !w.IsMovable() {
		return
	}

	outer := w.Bounds()
	work := mygo.Screen.DisplayMatching(outer).WorkArea
	target, ok := sessionFitBounds(outer, w.ContentBounds(), work, s.FrameWidth, s.FrameHeight, s.ControlBarVisible())
	if ok && target != outer {
		w.SetBounds(target)
	}
}

// All three rectangles are in local DIPs. Only the ratio of the frame's pixels matters.
func sessionFitBounds(outer, content, work mygo.Rectangle, frameW, frameH int, barVisible bool) (mygo.Rectangle, bool) {
	const minW, minH = sessionMinWidth, sessionMinHeight
	bar := 0
	if barVisible {
		bar = desktopui.SessionTitleBarHeight
	}
	if frameW <= 0 || frameH <= 0 || content.Width <= 0 || content.Height <= bar ||
		content.Width > outer.Width || content.Height > outer.Height {
		return mygo.Rectangle{}, false
	}

	// A smaller work area would cause Windows to enforce the minimum off-screen.
	extraW, extraH := outer.Width-content.Width, outer.Height-content.Height+bar
	if !validSessionAxis(work.X, work.Width, minW) || !validSessionAxis(work.Y, work.Height, minH) ||
		extraW >= minW || extraH >= minH {
		return mygo.Rectangle{}, false
	}

	// Keep the current width within the range allowed by the video height.
	// If the two axes conflict, use the largest picture and leave only the
	// unavoidable bars. Clamp before converting extreme aspect ratios to ints.
	clamp := func(v, lo, hi float64) float64 { return min(max(v, lo), hi) }
	aspect := float64(frameW) / float64(frameH)
	loH, hiH := float64(minH-extraH), float64(work.Height-extraH)
	width := clamp(float64(content.Width), loH*aspect, hiH*aspect)
	width = math.Round(clamp(width, float64(minW-extraW), float64(work.Width-extraW)))
	// Derive height from the rounded width so repeated clicks are stable.
	height := math.Round(clamp(width/aspect, loH, hiH))
	w, h := int(width)+extraW, int(height)+extraH
	return mygo.Rectangle{
		X: work.X + (work.Width-w)/2, Y: work.Y + (work.Height-h)/2,
		Width: w, Height: h,
	}, true
}
