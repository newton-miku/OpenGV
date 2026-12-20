package main

import (
	"github.com/egoist/mygo"
	"opengv/internal/desktopui"
	"opengv/internal/proto"
)

func (a *appWorkspace) preview(key proto.WindowStream) *desktopui.AppWindowPreview {
	for i := range a.view.Opened {
		if a.view.Opened[i].WindowStream == key {
			return &a.view.Opened[i]
		}
	}
	return nil
}

func (a *appWorkspace) activatePreview(key proto.WindowStream) {
	if p := a.windows[key.ID]; !a.closed && p != nil && p.WindowStream == key {
		showAppWindow(p.window)
	}
}

func (a *appWorkspace) closePreview(key proto.WindowStream) {
	if p := a.windows[key.ID]; !a.closed && p != nil && p.WindowStream == key {
		p.window.Close()
	}
}

// Layout uses outer rectangles in local DIPs. Leave room for a Windows frame
// and useful working space. Programmatic tiling never resizes remote apps.
type appPlacement struct {
	bounds               mygo.Rectangle
	display              mygo.Display
	minimized, maximized bool
}

func appTileRects(area mygo.Rectangle, count int) []mygo.Rectangle {
	const gap = 8
	const minW, minH = 424, 260
	if count < 2 || count > proto.MaxAppWindows || area.Width < minW || area.Height < minH {
		return nil
	}
	split := func(r mygo.Rectangle, vertical bool) (mygo.Rectangle, mygo.Rectangle) {
		a, b := r, r
		if vertical {
			a.Height = (r.Height - gap) / 2
			b.Height = r.Height - gap - a.Height
			b.Y += a.Height + gap
		} else {
			a.Width = (r.Width - gap) / 2
			b.Width = r.Width - gap - a.Width
			b.X += a.Width + gap
		}
		return a, b
	}
	// Portrait displays favor a top pane. If the short axis can't support
	// two panes, fall back to a single row/column of three equal panes.
	stacked := area.Height > area.Width
	for _, vertical := range []bool{stacked, !stacked} {
		lead, other := split(area, vertical)
		panes := []mygo.Rectangle{lead, other}
		if count == 3 {
			second, third := split(other, !vertical)
			panes = []mygo.Rectangle{lead, second, third}
		}
		ok := true
		for _, r := range panes {
			if r.Width < minW || r.Height < minH {
				ok = false
			}
		}
		if ok {
			return panes
		}
	}
	if count == 3 {
		if area.Width >= 3*minW+2*gap {
			first, rest := area, area
			first.Width = (area.Width - 2*gap) / 3
			rest.X += first.Width + gap
			rest.Width -= first.Width + gap
			second, third := split(rest, false)
			return []mygo.Rectangle{first, second, third}
		}
		if area.Height >= 3*minH+2*gap {
			first, rest := area, area
			first.Height = (area.Height - 2*gap) / 3
			rest.Y += first.Height + gap
			rest.Height -= first.Height + gap
			second, third := split(rest, true)
			return []mygo.Rectangle{first, second, third}
		}
	}
	return nil
}

func (a *appWorkspace) toggleLayout() {
	if a.closed || a.picker == nil {
		return
	}
	if a.view.Tiled {
		a.restoreLayout()
		return
	}
	if len(a.view.Opened) < 2 {
		return
	}
	area := mygo.Screen.DisplayMatching(a.picker.Bounds()).WorkArea
	panes := appTileRects(area, len(a.view.Opened))
	if panes == nil {
		a.view.Notice = "当前屏幕空间不足，请将窗口列表移至更大的屏幕后重试。"
		a.invalidatePicker()
		return
	}
	a.placements = make(map[proto.WindowStream]appPlacement, len(panes))
	a.view.Tiled = true // restore callbacks must not auto-fit a pane mid-layout
	for i, item := range a.view.Opened {
		p := a.windows[item.ID]
		w := p.window
		p.cancelResize()
		// Restore first: Bounds() on an iconic window points off-screen.
		saved := appPlacement{minimized: w.IsMinimized()}
		if saved.minimized {
			w.Restore()
		}
		saved.maximized = w.IsMaximized()
		if saved.maximized {
			w.Unmaximize()
		}
		saved.bounds = w.Bounds()
		saved.display = mygo.Screen.DisplayMatching(saved.bounds)
		a.placements[p.WindowStream] = saved
		w.SetBounds(panes[i])
	}
	a.view.Notice = ""
	a.invalidatePicker()
	a.picker.Minimize()
	// SetBounds alone doesn't raise a previously occluded window.
	for i := len(a.view.Opened) - 1; i >= 0; i-- {
		a.activatePreview(a.view.Opened[i].WindowStream)
	}
}

func (a *appWorkspace) restoreLayout() {
	if !a.view.Tiled {
		return
	}
	displays := mygo.Screen.Displays()
	var fallback mygo.Display
	if a.picker != nil && !a.picker.IsDestroyed() {
		fallback = mygo.Screen.DisplayMatching(a.picker.Bounds())
	} else if len(displays) > 0 {
		fallback = displays[0]
	}
	for _, item := range a.view.Opened {
		saved, ok := a.placements[item.WindowStream]
		if !ok {
			continue
		}
		p := a.windows[item.ID]
		p.cancelResize()
		w := p.window
		if w.IsMinimized() {
			w.Restore()
		}
		if w.IsMaximized() {
			w.Unmaximize()
		}
		w.SetBounds(saved.restoreBounds(displays, fallback))
		if saved.maximized {
			w.Maximize()
		}
		if saved.minimized {
			w.Minimize()
		}
	}
	a.placements = nil
	a.view.Tiled = false
	for _, p := range a.windows {
		a.applyNativeSize(p)
	}
	a.invalidatePicker()
}

// Match by monitor handle before coordinates: a moved secondary display may
// have a completely different work area. Never persist handles across runs.
func (p appPlacement) restoreBounds(displays []mygo.Display, fallback mygo.Display) mygo.Rectangle {
	area := fallback.WorkArea
	for _, d := range displays {
		if d.ID != 0 && d.ID == p.display.ID && d.WorkArea.Width > 0 && d.WorkArea.Height > 0 {
			area = d.WorkArea
			break
		}
	}
	r, old := p.bounds, p.display.WorkArea
	if area.Width <= 0 || area.Height <= 0 {
		return r
	}
	// Preserve size in DIPs and the fraction of available travel on each
	// axis. A right-aligned window stays right-aligned when a dock changes.
	axis := func(pos, size, from, span, to, limit int) (int, int) {
		newSize := min(size, limit)
		room := limit - newSize
		if span <= 0 {
			return min(max(pos, to), to+room), newSize
		}
		if span <= size {
			return to + room/2, newSize
		}
		offset := min(max(pos-from, 0), span-size)
		return to + int((int64(offset)*int64(room)+int64(span-size)/2)/int64(span-size)), newSize
	}
	r.X, r.Width = axis(r.X, r.Width, old.X, old.Width, area.X, area.Width)
	r.Y, r.Height = axis(r.Y, r.Height, old.Y, old.Height, area.Y, area.Height)
	return r
}
