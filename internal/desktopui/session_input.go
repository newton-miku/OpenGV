package desktopui

import (
	"math"

	"github.com/egoist/mygo/ui"
	"opengv/internal/shortcut"
)

// SessionInput is an event from the focused video surface, not from the
// title bar or the desktop. X and Y are normalized to the complete source
// image (including the parts cropped in the fill view). They are clamped
// for a captured drag; Inside says a new gesture can start here.
type SessionInput struct {
	Event  ui.InputEvent
	X, Y   int32
	Inside bool
	// Rel marks a relative-mode event: DX and DY carry the pointer movement in
	// raw mouse counts, and X/Y are not used for positioning the peer cursor.
	Rel    bool
	DX, DY int32
}

// ResetInput lets go of all forwarded inputs and disarms the canvas until
// the user clicks the video again. It is called only on the UI thread.
func (s *Session) ResetInput() {
	if target, ok := any(s.inputServices).(interface{ CancelVideoGesture() }); ok {
		target.CancelVideoGesture()
	}
	s.releaseMouse()
	s.mouse.swallowClick, s.mouse.gameButtons = false, 0
	if !s.inputArmed {
		return
	}
	s.echoText = ""
	s.inputArmed = false
	s.appKeys = appWindowKeys{}
	if s.OnInputReset != nil {
		s.OnInputReset()
	}
}

func (s *Session) inputAvailable() bool {
	return s.OnInput != nil && s.Frame != nil && s.FrameWidth > 0 && s.FrameHeight > 0 &&
		!s.ViewOnly && !s.Ended && !s.DisplayBusy
}

// shortcutKeyID pairs a release with its press, even after the modifiers have
// changed. Use the keyboard position when supplied (e.g. keypad vs main
// Enter). This is an identity only; never infer a shortcut from a raw Code.
type shortcutKeyID struct {
	code ui.KeyCode
	key  ui.Key
}

func keyID(ev ui.InputEvent) shortcutKeyID {
	if ev.Code != ui.CodeUnknown {
		return shortcutKeyID{code: ev.Code}
	}
	if ev.PhysicalKey != ui.KeyUnknown {
		return shortcutKeyID{key: ev.PhysicalKey}
	}
	return shortcutKeyID{key: ev.Key}
}

// MyGo shortcuts take the press before HandleInput, but deliver its release
// to whoever has focus now. Observe the actual key-down before that routing.
func (s *Session) observeShortcutPress(active [shortcut.ActionCount]sessionChord, ev ui.InputEvent) {
	if ev.Kind != ui.InputKeyDown || ev.Repeat {
		return
	}
	id := keyID(ev)
	delete(s.localShortcutKeys, id) // a previous release may have gone to another focus
	if ev.Key == ui.KeyUnknown {
		return // modifier/lock/unmapped raw events never claim a shortcut
	}
	for _, chord := range active {
		if chord.key == ev.Key && chord.mods == ev.Mods {
			s.markLocalShortcut(id)
			return
		}
	}
}

func (s *Session) markLocalShortcut(id shortcutKeyID) {
	if s.localShortcutKeys == nil {
		s.localShortcutKeys = make(map[shortcutKeyID]bool)
	}
	s.localShortcutKeys[id] = true
}

func (s *Session) takeShortcutTail(ev ui.InputEvent) bool {
	if ev.Kind != ui.InputKeyUp && !(ev.Kind == ui.InputKeyDown && ev.Repeat) {
		return false
	}
	id := keyID(ev)
	if !s.localShortcutKeys[id] {
		return false
	}
	if ev.Kind == ui.InputKeyUp {
		delete(s.localShortcutKeys, id)
	}
	return true
}

func (s *Session) modalOpen() bool {
	return s.qualityOpen || s.powerOpen || s.keymapOpen
}

func (s *Session) acceptsInput() bool {
	return s.inputAvailable() && !s.open && !s.menuOpen && !s.displayMenu && !s.modalOpen()
}

func (s *Session) inputCanvas(c *ui.Context, canvas ui.Element, app *AppWindowView) ui.Element {
	// PressedButton can make a focusable canvas a leaf button. Keep
	// notices in the accessibility tree even when input is disabled.
	canvas = canvas.Role(ui.RoleGroup).Label("远程画面")
	if !s.acceptsInput() {
		s.ResetInput()
		return canvas
	}
	s.inputServices = c.Services()
	// The pinned Windows video build can retain this particular canvas
	// through overlapping mouse presses. Never opt regular buttons in.
	if target, ok := any(canvas).(interface{ TrackVideoButtons() }); ok {
		target.TrackVideoButtons()
	}
	if canvas.FocusLeft() || (s.inputArmed && !s.inputSurface.Focused(c)) {
		s.ResetInput()
	}
	if app == nil {
		s.updateDesktopMouse(c, canvas)
	}
	return canvas.Focusable().FocusRing(false).Bind(&s.inputSurface).
		InputMethod(false).HandleInput(func(ev ui.InputEvent) bool {
		if app == nil && s.expireMouse() {
			return true // the event that broke capture must not click through
		}
		if s.takeShortcutTail(ev) {
			return true
		}
		if ev.Canceled {
			s.ResetInput()
			return true
		}
		// Focus can change between two input events without a view rebuild.
		if !s.acceptsInput() || !s.inputSurface.Focused(c) {
			s.ResetInput()
			return false
		}
		bounds := s.inputSurface.Bounds(c)
		x, y, inside := s.inputPosition(bounds.W, bounds.H, ev.X, ev.Y)
		if ev.Kind == ui.InputPointerDown {
			if !inside {
				s.ResetInput()
				return false
			}
			if ev.Pointer == ui.PointerMouse && ev.Button == 0 {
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
		relative := s.mouse.captured
		requestCapture := false
		if app != nil {
			switch ev.Kind {
			case ui.InputKeyDown, ui.InputKeyUp, ui.InputText, ui.InputCompose, ui.InputCommand:
				return app.keyboardInput(ev)
			}
		} else {
			switch ev.Kind {
			case ui.InputText, ui.InputCompose, ui.InputCommand:
				// The complete desktop always uses the remote layout and IME.
				return true
			case ui.InputKeyDown:
				if s.mouse.captured && ev.Mods == ui.Shift && (ev.Key == ui.KeyEscape || ev.Code == ui.CodeEscape) {
					// The canvas can be rearmed before Esc comes up.
					s.markLocalShortcut(keyID(ev))
					s.ResetInput()
					return true
				}
				// ResetInput clears the canvas's physical presses. Match tails
				// before remapping: a late Ctrl up must not release a new
				// CapsLock mapped to Ctrl after the next picture click.
				if ev.Repeat && !s.appKeys.pressed[keyID(ev)] {
					return true
				}
			case ui.InputKeyUp:
				id := keyID(ev)
				if !s.appKeys.pressed[id] {
					return true
				}
				delete(s.appKeys.pressed, id)
			case ui.InputPointerMove, ui.InputPointerDown, ui.InputPointerUp, ui.InputScroll:
				if ev.Kind != ui.InputScroll && ev.Pointer != ui.PointerMouse {
					break
				}
				// MyGo can deliver a move and a button/wheel before the next
				// frame. Neither may reposition the peer on entry, or while
				// a press from game mode is still down after leaving it.
				m := &s.mouse
				requestCapture = inside && !m.captured && s.OnCaptureMouse != nil && m.game()
				relative = relative || requestCapture || m.gameButtons != 0 || m.swallowClick
				if ev.Kind == ui.InputPointerMove && relative {
					// Only raw input moves the game. On reentry request a
					// frame so updateDesktopMouse can confirm canvas hover.
					return requestCapture
				}
				if requestCapture && (ev.Kind == ui.InputPointerDown || ev.Kind == ui.InputScroll) {
					// The canvas already won this hit test. Acquire before
					// sending anything: a failed attempt must not click through.
					s.startMouse()
					if !m.captured {
						return true
					}
					if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
						m.swallowClick = true
						return true
					}
				}
				if ev.Kind == ui.InputPointerDown && relative && ev.Button >= 0 {
					m.gameButtons |= 1 << ev.Button
				}
				if ev.Kind == ui.InputPointerUp && ev.Button >= 0 {
					m.gameButtons &^= 1 << ev.Button
					if m.swallowClick && ev.Button == 0 {
						m.swallowClick = false
						return true
					}
				}
			}
		}
		accepted := s.OnInput(SessionInput{Event: ev, X: x, Y: y, Inside: inside, Rel: relative})
		if accepted {
			if ev.Kind == ui.InputKeyDown && !ev.Repeat {
				if s.appKeys.pressed == nil {
					s.appKeys.pressed = make(map[shortcutKeyID]bool)
				}
				s.appKeys.pressed[keyID(ev)] = true
			}
			s.echoKey(ev)
		}
		// MyGo builds the entire view after each consumed input. Ordinary
		// mouse moves were already sent; only hover transitions in the
		// title/HUD, not every raw position, need to update local controls.
		// Keep consuming drags so the canvas retains the press and release.
		if ev.Kind == ui.InputPointerMove && ev.Pointer == ui.PointerMouse && ev.Button < 0 {
			return false
		}
		return accepted || requestCapture
	})
}

// sessionInputPosition mirrors MyGo's centered Contain and Cover transforms.
func sessionInputPosition(w, h float32, iw, ih int, cover bool, x, y float32) (int32, int32, bool) {
	if !(w > 0 && h > 0) || iw <= 0 || ih <= 0 {
		return 0, 0, false
	}
	scale := min(w/float32(iw), h/float32(ih))
	if cover {
		scale = max(w/float32(iw), h/float32(ih))
	}
	return sessionInputPlaced(w, h, iw, ih, scale, scale, x, y)
}

// inputPosition maps a pointer position through the scaling mode in force, so
// the coordinate the peer receives is the pixel under the cursor in every
// mode, including the stretched and the 1:1 views.
func (s *Session) inputPosition(w, h, x, y float32) (int32, int32, bool) {
	sx, sy := s.videoScales(w, h)
	return sessionInputPlaced(w, h, s.FrameWidth, s.FrameHeight, sx, sy, x, y)
}

// Share the exact projection between remote pointer input and local IME placement.
func (s *Session) videoScales(w, h float32) (float32, float32) {
	iw, ih := s.FrameWidth, s.FrameHeight
	if !(w > 0 && h > 0) || iw <= 0 || ih <= 0 {
		return 0, 0
	}
	fit := min(w/float32(iw), h/float32(ih))
	scaleX, scaleY := fit, fit
	switch s.videoScale {
	case sessionScaleFill:
		cover := max(w/float32(iw), h/float32(ih))
		scaleX, scaleY = cover, cover
	case sessionScaleStretch:
		scaleX, scaleY = w/float32(iw), h/float32(ih)
	case sessionScaleOriginal:
		scaleX, scaleY = 1, 1
	}
	return scaleX, scaleY
}

// sessionInputPlaced is the shared projection: the image is drawn centred at
// iw×ih scaled by (scaleX, scaleY) inside a w×h surface.
func sessionInputPlaced(w, h float32, iw, ih int, scaleX, scaleY, x, y float32) (int32, int32, bool) {
	if !(w > 0 && h > 0) || iw <= 0 || ih <= 0 || !(scaleX > 0) || !(scaleY > 0) ||
		math.IsNaN(float64(x)) || math.IsNaN(float64(y)) ||
		math.IsInf(float64(x), 0) || math.IsInf(float64(y), 0) {
		return 0, 0, false
	}
	width, height := float32(iw)*scaleX, float32(ih)*scaleY
	fx := (x - (w-width)*0.5) / width
	fy := (y - (h-height)*0.5) / height
	inside := x >= 0 && x < w && y >= 0 && y < h && fx >= 0 && fx < 1 && fy >= 0 && fy < 1
	normalize := func(v float32) int32 { return int32(math.Round(float64(min(1, max(0, v))) * 65535)) }
	return normalize(fx), normalize(fy), inside
}
