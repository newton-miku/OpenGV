package main

import (
	"math"

	"github.com/egoist/mygo"

	"opengv/internal/desktopui"
)

// fitSessionWindow is a one-shot UI-thread action, not a resize constraint.
func fitSessionWindow(w *mygo.Window, s *desktopui.Session) {
	if w == nil || s == nil || s.Ended || s.DisplayBusy || s.Frame == nil || s.FrameWidth <= 0 || s.FrameHeight <= 0 {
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
	const minW, minH = 800, 480 // Native outer limits in newSessionWindowWithView.
	bar := 0
	if barVisible {
		bar = desktopui.SessionTitleBarHeight
	}
	if frameW <= 0 || frameH <= 0 || content.Width <= 0 || content.Height <= bar ||
		content.Width > outer.Width || content.Height > outer.Height {
		return mygo.Rectangle{}, false
	}

	// A smaller work area would cause Windows to enforce the minimum off-screen.
	validAxis := func(origin, size, minimum int) bool {
		return size >= minimum && size <= math.MaxInt32 && origin >= math.MinInt32 && origin <= math.MaxInt32-size
	}
	extraW, extraH := outer.Width-content.Width, outer.Height-content.Height+bar
	if !validAxis(work.X, work.Width, minW) || !validAxis(work.Y, work.Height, minH) ||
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
