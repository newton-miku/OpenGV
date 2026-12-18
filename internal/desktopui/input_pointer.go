package desktopui

import (
	"math/bits"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (s *Session) bindCanvasMouse(canvas ui.Element, app *AppWindowView) {
	c, m := ui.Current(), &s.mouse
	inside := ui.NewSignal(false)
	cursor := func() style.CursorShape {
		revision()
		if app == nil && m.captured {
			return style.CursorNone
		}
		if app != nil && s.inputArmed && !app.InputBlocked && inside.Get() && s.appKeys.shape != 0 {
			return s.appKeys.shape
		}
		return style.CursorDefault
	}
	canvas.Style(style.Cursor(cursor)).OnHover(func(in bool) {
		m.over = in
		if !in && !m.held() {
			m.positioned = false
			inside.Set(false)
		}
	})
	if app != nil {
		ui.Watch(func() bool {
			revision()
			size := c.Size().Get()
			_, _, ok := s.inputPosition(size.Width, size.Height, m.x, m.y)
			return m.positioned && ok
		}, func(ok, _ bool) { inside.Set(ok) })
	}

	// OnPointer captures a single press. While several buttons overlap,
	// remember whether MyGo still owns one, so the release observer only
	// supplies edges for which OnPointer will no longer be called.
	press := false
	dispatch := func(in SessionInput) bool {
		ev := &in.Event
		if ev.Canceled {
			s.ResetInput()
			Refresh()
			return true
		}
		if ev.Pointer != ui.PointerMouse {
			return false
		}
		if ev.Kind == InputPointerMove && m.positioned && m.x == ev.X && m.y == ev.Y {
			// MyGo also reports the stationary pointer on modifier changes.
			return false
		}
		m.x, m.y, m.positioned = ev.X, ev.Y, true
		bounds := canvas.Bounds()
		in.X, in.Y, in.Inside = s.inputPosition(bounds.W, bounds.H, m.x, m.y)
		if app != nil {
			inside.Set(in.Inside)
		} else if ev.Kind == InputPointerMove && m.held() {
			s.trackHUDPointer()
		}
		return s.canvasMouse(app, in)
	}
	pointer := func(p ui.PointerEvent) {
		ev := ui.InputEvent{Button: p.Button, Clicks: p.Clicks, X: p.X, Y: p.Y, Mods: p.Mods, Pointer: p.Pointer, Pressure: p.Pressure}
		switch p.Kind {
		case ui.PointerPress:
			press = true
			ev.Kind = ui.InputPointerDown
		case ui.PointerRelease, ui.PointerCancel:
			press = false
			ev.Kind, ev.Canceled = ui.InputPointerUp, p.Kind == ui.PointerCancel
		case ui.PointerMove:
			if !m.held() {
				return // the owner was reset during the press
			}
			ev.Kind = InputPointerMove
			ev.Button = bits.TrailingZeros8(m.buttons)
		}
		dispatch(SessionInput{Event: ev})
	}
	move := func(x, y float32) {
		button := -1
		if m.held() {
			button = bits.TrailingZeros8(m.buttons)
		}
		dispatch(SessionInput{Event: ui.InputEvent{Kind: InputPointerMove, X: x, Y: y, Button: button, Pointer: ui.PointerMouse, Mods: c.Modifiers()}})
	}
	scroll := func(w ui.ScrollEvent) bool {
		return dispatch(SessionInput{Event: ui.InputEvent{Kind: InputScroll, X: w.X, Y: w.Y, Pointer: ui.PointerMouse, Mods: w.Mods}, ScrollDX: w.DX, ScrollDY: w.DY})
	}
	canvas.OnPointer(pointer).OnPointerMove(move).OnScroll(scroll)

	// Windows keeps routing captured mouse events outside the client area
	// until the last button comes up. Cover that signed coordinate range
	// for the duration of the drag, including any local title controls.
	ui.Overlay(func() {
		const extent = 32768
		guard := ui.Box().Style(style.Position(style.Absolute), style.Left(-extent), style.Top(-extent),
			style.Width(2*extent), style.Height(2*extent), style.Cursor(cursor)).
			AccessHidden(true).KeepFocus().HitTest(func(float32, float32, ui.Rect) bool { return m.held() })
		toCanvas := func(x, y float32) (float32, float32) {
			x, y, _ = canvas.WindowToLocal(guard.LocalToWindow(x, y))
			return x, y
		}
		guard.OnPointer(func(p ui.PointerEvent) {
			p.X, p.Y, _ = canvas.WindowToLocal(p.Window.X, p.Window.Y)
			if p.Kind == ui.PointerPress && !canvas.Bounds().Contains(p.Window) {
				press = true // a second press above local controls is inert
				return
			}
			pointer(p)
		}).OnPointerMove(func(x, y float32) {
			move(toCanvas(x, y))
		}).OnScroll(func(w ui.ScrollEvent) bool {
			w.X, w.Y = toCanvas(w.X, w.Y)
			return scroll(w)
		}).ObserveInput(func(ev ui.InputEvent) {
			if !press && ev.Kind == ui.InputPointerUp && m.held() {
				ev.X, ev.Y = toCanvas(ev.X, ev.Y)
				dispatch(SessionInput{Event: ev})
			}
		})
	})
}

func (s *Session) canvasMouse(app *AppWindowView, in SessionInput) bool {
	m, ev := &s.mouse, in.Event
	if app == nil && ev.Kind != InputPointerMove && s.expireMouse() {
		Refresh()
		return true
	}
	if !s.acceptsInput() || !s.inputSurface.Focused() {
		if s.inputArmed {
			s.ResetInput()
			Refresh()
		}
		return false
	}
	if ev.Kind == ui.InputPointerDown {
		if !in.Inside {
			s.ResetInput()
			Refresh()
			return false
		}
		if ev.Button == 0 {
			s.inputArmed = true
			if app != nil {
				s.appKeys.x, s.appKeys.y = ev.X, ev.Y
				s.appKeys.rejected = false
			}
		}
	}
	if !s.inputArmed {
		return false
	}
	if ev.Kind == ui.InputPointerDown || ev.Kind == ui.InputPointerUp {
		if ev.Button < 0 || ev.Button > 2 {
			return false
		}
		mask := uint8(1 << ev.Button)
		if ev.Kind == ui.InputPointerDown {
			m.buttons |= mask
		} else if m.buttons&mask == 0 {
			return true
		} else {
			m.buttons &^= mask
		}
		defer Refresh()
	}
	if app == nil {
		lock := in.Inside && !m.captured && s.OnCaptureMouse != nil && m.game()
		in.Rel = m.captured || lock || m.gameButtons != 0 || m.swallowClick
		if ev.Kind == InputPointerMove && in.Rel {
			// Only raw counts move the view. Wait for a possible acquisition
			// click in this batch before locking in response to hover alone.
			if lock && !m.pending {
				m.pending = true
				ui.Current().Post(func() {
					m.pending = false
					s.captureUnderPointer()
				})
			}
			return true
		}
		if lock && (ev.Kind == ui.InputPointerDown || ev.Kind == InputScroll) {
			s.startMouse()
			if ev.Kind == InputScroll {
				defer Refresh()
			}
			if !m.captured {
				return true
			}
			if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
				m.swallowClick = true
				return true
			}
		}
		if ev.Kind == ui.InputPointerDown && in.Rel {
			m.gameButtons |= 1 << ev.Button
		}
		if ev.Kind == ui.InputPointerUp {
			m.gameButtons &^= 1 << ev.Button
			if m.swallowClick && ev.Button == 0 {
				m.swallowClick = false
				return true
			}
		}
	}
	return s.OnInput(in)
}
