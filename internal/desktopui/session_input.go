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
	// surface pixels, and X/Y are not used for positioning the peer cursor.
	Rel    bool
	DX, DY int32
}

// ResetInput lets go of all forwarded inputs and disarms the canvas until
// the user clicks the video again. It is called only on the UI thread.
func (s *Session) ResetInput() {
	s.relSeen, s.relSkip = false, false
	if !s.inputArmed {
		return
	}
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
			if s.localShortcutKeys == nil {
				s.localShortcutKeys = make(map[shortcutKeyID]bool)
			}
			s.localShortcutKeys[id] = true
			return
		}
	}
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

func (s *Session) inputCanvas(c *ui.Context, canvas ui.Element, app *AppWindowView) ui.Element {
	if !s.inputAvailable() || s.open || s.menuOpen || s.displayMenu || s.qualityOpen || s.powerOpen || s.keymapOpen {
		s.ResetInput()
		return canvas
	}
	if canvas.FocusLeft() || (s.inputArmed && !s.inputSurface.Focused(c)) {
		s.ResetInput()
	}
	return canvas.Label("远程画面").Focusable().FocusRing(false).Bind(&s.inputSurface).
		InputMethod(false).HandleInput(func(ev ui.InputEvent) bool {
		if s.takeShortcutTail(ev) {
			return true
		}
		if ev.Canceled {
			s.ResetInput()
			return true
		}
		// Focus can change between two input events without a view rebuild.
		if !s.inputAvailable() || s.open || s.menuOpen || s.displayMenu || s.qualityOpen || s.powerOpen || s.keymapOpen || !s.inputSurface.Focused(c) {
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
		if app != nil {
			switch ev.Kind {
			case ui.InputKeyDown, ui.InputKeyUp, ui.InputText, ui.InputCompose, ui.InputCommand:
				return app.keyboardInput(ev)
			}
		}
		s.echoKey(ev)
		if !s.MouseModeRelative {
			return s.OnInput(SessionInput{Event: ev, X: x, Y: y, Inside: inside})
		}
		// Relative mode reports movement, so the pointer is warped back to the middle
		// after each delta. The warp itself generates one synthetic move: it re-seeds
		// the origin and must never reach the peer as motion.
		if s.relSkip {
			s.relSkip = false
			s.relSeen, s.relX, s.relY = true, ev.X, ev.Y
			return true
		}
		dx, dy := int32(0), int32(0)
		if s.relSeen {
			dx = int32(math.Round(float64(ev.X - s.relX)))
			dy = int32(math.Round(float64(ev.Y - s.relY)))
		}
		s.relSeen, s.relX, s.relY = true, ev.X, ev.Y
		if ev.Kind == ui.InputPointerMove && dx == 0 && dy == 0 {
			return true
		}
		if (dx != 0 || dy != 0) && s.OnRecenterCursor != nil {
			s.OnRecenterCursor()
			s.relSkip = true
		}
		return s.OnInput(SessionInput{Event: ev, X: x, Y: y, Inside: inside, Rel: true, DX: dx, DY: dy})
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
