package desktopui

import (
	"math"

	"github.com/egoist/mygo/ui"
	"opengv/internal/shortcut"
)

// MyGo reports movement and wheel input separately from the observed edges.
// Reserve two application kinds so the queue can keep one ordered stream.
const (
	InputPointerMove ui.InputKind = 0x80 + iota
	InputScroll
)

// SessionInput is an event from the focused video surface, not from the
// title bar or the desktop. X and Y are normalized to the complete source
// image (including the parts cropped in the fill view). They are clamped
// for a captured drag; Inside says a new gesture can start here.
type SessionInput struct {
	Event  ui.InputEvent
	X, Y   int32
	Inside bool
	// ScrollDX and ScrollDY are wheel/trackpad distances in DIPs.
	ScrollDX, ScrollDY float32
	// Rel marks a relative-mode event: DX and DY carry the pointer movement in
	// raw mouse counts, and X/Y are not used for positioning the peer cursor.
	Rel    bool
	DX, DY int32
}

// ResetInput lets go of all forwarded inputs and disarms the canvas until
// the user clicks the video again. It is called only on the UI thread.
func (s *Session) ResetInput() {
	s.mouse.buttons = 0
	s.mouse.swallowClick, s.mouse.gameButtons = false, 0
	s.releaseMouse()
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
	return s.OnInput != nil && s.hasFrame() && s.FrameWidth > 0 && s.FrameHeight > 0 &&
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
	if ev.Physical != ui.KeyUnknown {
		return shortcutKeyID{key: ev.Physical}
	}
	return shortcutKeyID{key: ev.Key}
}

// Observe the press before OnKey, which must yield it to the window
// shortcut. Its repeat or release may arrive after the canvas is rearmed.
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

// Keep one focus target for the lifetime of the surface. The image, menus,
// overlays and controller callbacks can all change while a key is down.
func (s *Session) inputCanvas(canvas ui.Element, app *AppWindowView) ui.Element {
	c := ui.Current()
	canvas.Role(ui.RoleGroup).Label("远程画面").Focusable().FocusRing(false).Ref(&s.inputSurface).
		DimDisabled(false).Disabled(func() bool {
		revision()
		return !s.inputAvailable() && (s.OnSurfaceClick == nil || s.ViewOnly)
	}).
		OnFocusLeave(func() {
			if s.inputArmed || s.mouse.held() {
				s.ResetInput()
				Refresh()
			}
		}).
		OnKey(func(k ui.KeyEvent) bool { return s.canvasKey(app, ui.InputKeyDown, k) }).
		OnKeyUp(func(k ui.KeyEvent) bool { return s.canvasKey(app, ui.InputKeyUp, k) })
	if app != nil {
		canvas.TextInputClient(appTextClient{v: app, size: c.Size()})
	} else {
		// Raw mouse failures also arrive directly from the native window
		// procedure, outside a MyGo handler.
		s.mouse.invalidate = func() { c.Post(Refresh) }
	}
	s.bindCanvasMouse(canvas, app)
	ui.Watch(revision, func(_, _ uint64) {
		if !s.acceptsInput() || s.inputArmed && !canvas.Focused() {
			s.ResetInput()
			return
		}
		if app == nil {
			s.updateDesktopMouse()
		}
	})
	ui.OnCleanup(func() {
		s.mouse.invalidate = nil
		s.ResetInput()
		s.inputSurface = ui.Element{}
	})
	return canvas
}

func (s *Session) canvasKey(app *AppWindowView, kind ui.InputKind, k ui.KeyEvent) bool {
	ev := ui.InputEvent{Kind: kind, Key: k.Key, Physical: k.Physical, Code: k.Code, Mods: k.Mods, Repeat: k.Repeat}
	if s.takeShortcutTail(ev) {
		return true
	}
	id := keyID(ev)
	// ObserveInput marked this particular down. Return it to MyGo's
	// window shortcut handler, which runs after the focused element.
	if kind == ui.InputKeyDown && !ev.Repeat && s.localShortcutKeys[id] {
		return false
	}
	if app == nil && s.expireMouse() {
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
	if !s.inputArmed {
		return false
	}
	if app != nil {
		return app.keyboardInput(ev)
	}
	if kind == ui.InputKeyDown && s.mouse.captured && ev.Mods == ui.Shift && (ev.Key == ui.KeyEscape || ev.Code == ui.CodeEscape) {
		s.markLocalShortcut(id)
		s.ResetInput()
		Refresh()
		return true
	}
	// Pair the physical edges before remapping. A late Ctrl up must not
	// release a new CapsLock mapped to Ctrl after the next picture click.
	if (kind == ui.InputKeyUp || ev.Repeat) && !s.appKeys.pressed[id] {
		return true
	}
	if kind == ui.InputKeyUp {
		delete(s.appKeys.pressed, id)
	}
	accepted := s.OnInput(SessionInput{Event: ev, Rel: s.mouse.captured})
	if accepted && kind == ui.InputKeyDown && s.inputArmed {
		if !ev.Repeat {
			if s.appKeys.pressed == nil {
				s.appKeys.pressed = make(map[shortcutKeyID]bool)
			}
			s.appKeys.pressed[id] = true
		}
		if s.KeyEcho {
			s.echoKey(ev)
			Refresh()
		}
	}
	return accepted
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
