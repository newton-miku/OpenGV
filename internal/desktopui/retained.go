package desktopui

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// Each top-level view projects one controller model. Only model changes
// invalidate its bindings. In particular a video Present, mouse move or
// redraw of the native window never bumps this signal. Main thread only.
var revisions = make(map[*ui.Context]*ui.Signal[uint64])

func mount() {
	c := ui.Current()
	if revisions[c] != nil {
		return
	}
	revisions[c] = ui.NewSignal(uint64(0))
	ui.OnCleanup(func() { delete(revisions, c) })
}

func revision() uint64 {
	if sig := revisions[ui.Current()]; sig != nil {
		return sig.Get()
	}
	return 0
}

// Refresh publishes controller state to the current window, inside a MyGo
// handler or Update. Call Invalidate instead from a window or worker callback.
func Refresh() {
	if sig := revisions[ui.Current()]; sig != nil {
		sig.Set(sig.Peek() + 1)
	}
}

func action(fn func()) func() {
	if fn == nil {
		return nil
	}
	return func() {
		fn()
		Refresh()
	}
}

// Update posts model mutations to their owner. MyGo may drain posted work
// after detaching a window, in which case there is no UI context to refresh.
func Update(w *mygo.Window, fn func()) {
	w.Update(func() {
		if fn != nil {
			fn()
		}
		if !w.IsDestroyed() {
			Refresh()
		}
	})
}

func Updater(w *mygo.Window) func(func()) {
	return func(fn func()) { Update(w, fn) }
}

func Invalidate(w *mygo.Window) { Update(w, nil) }

// editSignal keeps the retained editor mounted while the application
// receives unrelated updates. Never rebuild a form on every keystroke.
func editSignal(p *string) *ui.Signal[string] {
	s := ui.NewSignal(*p)
	ui.Watch(revision, func(_, _ uint64) { s.Set(*p) })
	ui.Watch(s.Get, func(v, _ string) { *p = v })
	return s
}

func boolSignal(p *bool) *ui.Signal[bool] {
	s := ui.NewSignal(*p)
	ui.Watch(revision, func(_, _ uint64) { s.Set(*p) })
	ui.Watch(s.Get, func(v, _ bool) {
		if *p != v {
			*p = v
			Refresh()
		}
	})
	return s
}
