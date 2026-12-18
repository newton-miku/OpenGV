package desktopui

import (
	"unicode/utf8"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"opengv/internal/proto"
)

// Only the app proxy binds an IME. All transient state belongs to the click
// which armed this surface: a menu, resize, blur or disconnect discards it.
type appWindowKeys struct {
	shape                style.CursorShape
	remote               ui.Rect                // normalized to the unscaled source window
	pressed              map[shortcutKeyID]bool // true if a physical down reached OnInput
	x, y                 float32
	preedit              string
	caret                int
	ignoreText, rejected bool
}

func (v *AppWindowView) localIME() bool { return v.OnText != nil && !v.physicalKeys }

// On Windows, a printable key arrives before WM_CHAR. In local IME mode
// forward the committed character, not both events. Num Lock off reports a
// navigation key even though its physical position is still on the keypad.
func appPrintableKey(ev ui.InputEvent) bool {
	if ev.Key >= ui.KeyDelete && ev.Key <= ui.KeyDown {
		return false
	}
	c := ev.Code
	return c >= ui.CodeKeyA && c <= ui.CodeDigit0 || c >= ui.CodeSpace && c <= ui.CodeSlash ||
		c >= ui.CodeNumpadDivide && c <= ui.CodeNumpadAdd || c >= ui.CodeNumpad1 && c <= ui.CodeNumpadDecimal ||
		c == ui.CodeIntlBackslash || c == ui.CodeIntlRo || c == ui.CodeIntlYen ||
		c == ui.CodeUnknown && (ev.Key == ui.KeySpace || ev.Key >= ui.KeyMinus && ev.Key <= ui.KeyBackquote || ev.Key >= ui.Key0 && ev.Key <= ui.KeyZ)
}

func (v *AppWindowView) keyboardInput(ev ui.InputEvent) bool {
	s := &v.Surface
	k := &s.appKeys
	switch ev.Kind {
	case ui.InputCommand:
		return true // no local edit commands or clipboard operations
	case ui.InputCompose:
		if v.localIME() {
			k.preedit, k.caret = ev.Text, ev.Caret
			k.ignoreText = false
		}
		return true
	case ui.InputText:
		k.preedit, k.caret = "", 0
		if v.localIME() && !k.ignoreText && ev.Text != "" {
			k.rejected = !proto.ValidAppWindowText(ev.Text)
			if !k.rejected {
				v.OnText(ev.Text)
			}
		}
		return true
	}
	id := keyID(ev)
	physical, held := k.pressed[id]
	if ev.Kind == ui.InputKeyUp {
		delete(k.pressed, id)
		k.ignoreText = false
		if physical {
			s.OnInput(SessionInput{Event: ev})
		}
		return true
	}
	// Shell shortcuts belong to this PC. In particular, don't also forward
	// Alt+F4 to the remote application when Windows closes the local task.
	if ev.Mods&ui.Super != 0 || ev.Code == ui.CodeSuperLeft || ev.Code == ui.CodeSuperRight ||
		ev.Mods&ui.Alt != 0 && (ev.Key == ui.KeyF4 || ev.Key == ui.KeyTab || ev.Key == ui.KeySpace) {
		k.ignoreText = true
		return false
	}
	if ev.Repeat && !held {
		k.ignoreText = true // a key held across focus boundaries
		return true
	}
	if !held {
		physical = !v.localIME() || (k.preedit == "" && (ev.Mods&(ui.Ctrl|ui.Alt) != 0 || !appPrintableKey(ev)))
	}
	k.ignoreText = physical && appPrintableKey(ev)
	if physical {
		physical = s.OnInput(SessionInput{Event: ev})
	}
	if k.pressed == nil {
		k.pressed = make(map[shortcutKeyID]bool)
	}
	k.pressed[id] = physical
	// Taking a printable key suppresses its WM_CHAR on Windows. Leave it
	// to the local input method, including repeats of a held letter.
	return !v.localIME() || k.ignoreText || !appPrintableKey(ev)
}

var appCursors = [...]style.CursorShape{
	proto.AppCursorArrow: style.CursorDefault, proto.AppCursorText: style.CursorText, proto.AppCursorPointer: style.CursorPointer,
	proto.AppCursorMove: style.CursorMove, proto.AppCursorEW: style.CursorResizeEW, proto.AppCursorNS: style.CursorResizeNS,
	proto.AppCursorNWSE: style.CursorResizeNWSE, proto.AppCursorNESW: style.CursorResizeNESW,
	proto.AppCursorNotAllowed: style.CursorNotAllowed, proto.AppCursorCrosshair: style.CursorCrosshair,
	proto.AppCursorWait: style.CursorWait, proto.AppCursorProgress: style.CursorProgress, proto.AppCursorHelp: style.CursorHelp,
}

// UpdateInputHints never arms the surface. Both hints expire with its focus.
func (v *AppWindowView) UpdateInputHints(n *proto.NativeWindowInfo) {
	s := &v.Surface
	if !s.inputArmed || n == nil || n.Width <= 0 || n.Height <= 0 || int(n.Cursor) >= len(appCursors) {
		return
	}
	k := &s.appKeys
	k.shape = appCursors[n.Cursor]
	k.remote = ui.Rect{X: float32(n.CaretX) / float32(n.Width), Y: float32(n.CaretY) / float32(n.Height), H: float32(n.CaretH) / float32(n.Height)}
}

// Prefer the remote system caret. Custom-drawn fields and older hosts fall
// back to the last click. No text from the remote document is required.
func (s *Session) compositionBounds(size ui.Size) (ui.Rect, ui.Rect) {
	k := &s.appKeys
	width, height := size.Width, size.Height
	x, y := k.x, k.y
	if r := k.remote; r.H > 0 {
		sx, sy := s.videoScales(width, height)
		x = width/2 + (r.X-0.5)*sx*float32(s.FrameWidth)
		y = height/2 + (r.Y+r.H/2-0.5)*sy*float32(s.FrameHeight)
	}
	textWidth, offset := float32(0), float32(0)
	if k.preedit != "" {
		layout := ui.ShapeText(k.preedit, style.FontSize(14), 0)
		textWidth = layout.Width
		offset, _, _ = layout.Caret(max(0, min(k.caret, len(layout.Runes))))
	}
	box := ui.Rect{W: min(width-8, textWidth+18), H: 26}
	box.X = max(4, min(x-8, width-box.W-4))
	box.Y = max(4, min(y-13, height-box.H-4))
	caret := ui.Rect{X: box.X + min(box.W-6, offset+8), Y: box.Y, W: 1, H: box.H}
	return box, caret
}

func drawComposition(text string, box, caret ui.Rect) {
	ui.Box().Style(style.Position(style.Absolute), style.Left(box.X), style.Top(box.Y),
		style.Width(box.W), style.Height(box.H), style.Padding(0, 8), style.Align(style.Center), style.Justify(style.Center),
		style.Radius(5), style.Background(colWhite), style.BorderWidth(1), style.BorderColor(colBlueD),
		style.Shadow(style.BoxShadow{Y: 2, Blur: 8, Spread: -2, Color: colMenuShade})).PassThrough(true).Children(func() {
		ui.Text(text).Style(style.SingleLine(true), style.Width(style.Fill), style.FontSize(14), style.TextColor(colSessTitle)).PassThrough(true)
	})
	ui.Box().Style(style.Position(style.Absolute), style.Left(caret.X), style.Top(caret.Y+5), style.Width(1), style.Height(16), style.Background(colBlueD)).PassThrough(true)
}

// appTextClient exposes only the current preedit to the local input method.
// A blur discards it. The remote application's document and clipboard are
// never queried, and a disabled client cannot receive late commits.
type appTextClient struct {
	v *AppWindowView
	// IMM can request the caret after the edit handler has returned.
	// Keep the owning window's size available without a current context.
	size ui.Reader[ui.Size]
}

func (a appTextClient) ReadOnly() bool {
	s := &a.v.Surface
	return !s.inputArmed || !s.inputSurface.Focused() || !s.acceptsInput() || !a.v.localIME()
}

func (a appTextClient) NoInputMethod() bool { return a.ReadOnly() }

func (a appTextClient) TextForRange(r ui.TextInputRange) (string, ui.TextInputRange) {
	p := a.v.Surface.appKeys.preedit
	from := ui.UTF16ByteOffset(p, min(r.Start, r.End))
	to := ui.UTF16ByteOffset(p, max(r.Start, r.End))
	return p[from:to], ui.TextInputRange{Start: ui.UTF16Len(p[:from]), End: ui.UTF16Len(p[:to])}
}

func (a appTextClient) Selection() ui.TextInputSelection {
	k := &a.v.Surface.appKeys
	runes := []rune(k.preedit)
	pos := ui.UTF16Len(string(runes[:max(0, min(k.caret, len(runes)))]))
	return ui.TextInputSelection{Range: ui.TextInputRange{Start: pos, End: pos}}
}

func (a appTextClient) MarkedRange() (ui.TextInputRange, bool) {
	p := a.v.Surface.appKeys.preedit
	return ui.TextInputRange{End: ui.UTF16Len(p)}, p != ""
}

func (a appTextClient) ReplaceText(_ *ui.TextInputRange, text string) {
	if !a.ReadOnly() {
		k := &a.v.Surface.appKeys
		wasComposing, rejected := k.preedit != "", k.rejected
		a.v.keyboardInput(ui.InputEvent{Kind: ui.InputText, Text: text})
		if wasComposing || rejected != k.rejected {
			Refresh()
		}
	}
}

func (a appTextClient) SetMarkedText(_ *ui.TextInputRange, text string, selected ui.TextInputRange) {
	if !a.ReadOnly() {
		caret := utf8.RuneCountInString(text[:ui.UTF16ByteOffset(text, selected.End)])
		a.v.keyboardInput(ui.InputEvent{Kind: ui.InputCompose, Text: text, Caret: caret})
		Refresh()
	}
}

func (a appTextClient) UnmarkText() {
	k := &a.v.Surface.appKeys
	if k.preedit != "" {
		k.preedit, k.caret = "", 0
		Refresh()
	}
}

func (a appTextClient) BoundsForRange(r ui.TextInputRange) (ui.Rect, ui.TextInputRange, bool) {
	_, caret := a.v.Surface.compositionBounds(a.size.Get())
	return caret, r, true
}

// A pointer press acts on the remote window, never a local paste target.
func (a appTextClient) IndexForPoint(ui.Point) (int, bool) { return 0, false }
