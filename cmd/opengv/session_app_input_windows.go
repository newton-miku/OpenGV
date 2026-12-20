package main

import (
	"opengv/internal/desktopui"
	"opengv/internal/proto"
)

// A queued click, key or IME commit belongs to a particular focus interval,
// not just to an HWND. Blur revokes that interval, even across a rapid refocus.
type appRequest struct {
	proto.AppWindowRequest
	focus, reset <-chan struct{}
}

// Called under the control writer lock. Never inspect a MyGo view here.
func (a *appWorkspace) currentAppRequest(q appRequest) bool {
	switch q.Op {
	case proto.WindowList, proto.WindowBlur, proto.WindowClose:
		return true
	case proto.WindowInput, proto.WindowText:
		if q.focus == nil {
			return false
		}
		select {
		case <-q.focus:
			return false
		default:
		}
	}
	_, live := a.videos.Load(q.WindowStream)
	return live
}

func (a *appWorkspace) acceptsAppInput(p *appProxy) bool {
	s := &p.view.Surface
	return !a.closed && !a.desktop.Ended && !a.view.Denied && a.windows[p.ID] == p &&
		!s.Ended && !s.DisplayBusy && !s.ViewOnly && !p.size.dragging && s.FrameWidth > 0 && s.FrameHeight > 0 &&
		(p.window == nil || p.window.IsFocused() && !p.window.IsMinimized())
}

func (a *appWorkspace) blurApp(p *appProxy) {
	if p.focus == nil {
		return
	}
	close(p.focus)
	p.focus = nil
	if p.keys != nil {
		clear(p.keys.heldMapping)
	}
	if !p.view.Surface.Ended {
		a.send(proto.AppWindowRequest{WindowStream: p.WindowStream, Op: proto.WindowBlur})
	}
}

func (a *appWorkspace) appInput(p *appProxy, in desktopui.SessionInput) bool {
	if a.input == nil || in.Rel || !a.acceptsAppInput(p) {
		return false
	}
	item, ok := liveInputFromUI(in, a.input.wheelDIPs)
	if !ok {
		return false
	}
	e := item.event
	click := e.Type == proto.InMouseBtn && e.P1 == 1 && e.P2 == 1
	var reset <-chan struct{}
	if p.focus == nil {
		if !click {
			return false
		}
		p.focus = make(chan struct{})
		// Order any outstanding desktop releases before the new left press.
		// Request this on the UI thread, never clear newer input in the worker.
		reset = a.input.requestReset()
	}
	if click && p.view.InputBlocked {
		p.view.InputBlocked = false
		p.video.interrupt() // a second rejection must reach the UI too
	}
	if e.Type == proto.InKey {
		// Share the mapping policy, not the desktop's held keys or its queue.
		// A suppressed duplicate down still needs its matching physical up.
		if p.keys == nil {
			p.keys = &liveInputQueue{}
		}
		a.input.kmMu.Lock()
		p.keys.km = a.input.km
		a.input.kmMu.Unlock()
		if !p.keys.mapHeldKey(&item) {
			return true
		}
	}
	if len(a.requests) > 8 && (e.Type == proto.InMouseAbs || e.Type == proto.InMouseWheel || item.repeat) {
		return true // reserve space for releases, blur and close
	}
	q := proto.AppWindowRequest{WindowStream: p.WindowStream, Op: proto.WindowInput, Event: item.event,
		X: uint16(min(65535, max(0, in.X))), Y: uint16(min(65535, max(0, in.Y)))}
	a.queueApp(appRequest{AppWindowRequest: q, focus: p.focus, reset: reset})
	return true
}
