package desktopui

import (
	"github.com/egoist/mygo/ui"
	"opengv/internal/proto"
)

// Only the app proxy binds an IME. All transient state belongs to the click
// which armed this surface: a menu, resize, blur or disconnect discards it.
type appWindowKeys struct {
	shape                ui.Cursor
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
	return true
}

var appCursors = [...]ui.Cursor{
	proto.AppCursorArrow: ui.CursorDefault, proto.AppCursorText: ui.CursorText, proto.AppCursorPointer: ui.CursorPointer,
	proto.AppCursorMove: ui.CursorMove, proto.AppCursorEW: ui.CursorResizeEW, proto.AppCursorNS: ui.CursorResizeNS,
	proto.AppCursorNWSE: ui.CursorResizeNWSE, proto.AppCursorNESW: ui.CursorResizeNESW,
	proto.AppCursorNotAllowed: ui.CursorNotAllowed, proto.AppCursorCrosshair: ui.CursorCrosshair,
	proto.AppCursorWait: ui.CursorWait, proto.AppCursorProgress: ui.CursorProgress, proto.AppCursorHelp: ui.CursorHelp,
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
func (s *Session) compositionBounds(c *ui.Context) (ui.Rect, ui.Rect) {
	k := &s.appKeys
	width, height := c.Size()
	x, y := k.x, k.y
	if r := k.remote; r.H > 0 {
		sx, sy := s.videoScales(width, height)
		x = width/2 + (r.X-0.5)*sx*float32(s.FrameWidth)
		y = height/2 + (r.Y+r.H/2-0.5)*sy*float32(s.FrameHeight)
	}
	textWidth, offset := float32(0), float32(0)
	if k.preedit != "" {
		textWidth, _ = c.MeasureText(0, ui.Span{Text: k.preedit, Size: 14})
		runes := []rune(k.preedit)
		offset, _ = c.MeasureText(0, ui.Span{Text: string(runes[:max(0, min(k.caret, len(runes)))]), Size: 14})
	}
	box := ui.Rect{W: min(width-8, textWidth+18), H: 26}
	box.X = max(4, min(x-8, width-box.W-4))
	box.Y = max(4, min(y-13, height-box.H-4))
	caret := ui.Rect{X: box.X + min(box.W-6, offset+8), Y: box.Y, W: 1, H: box.H}
	return box, caret
}

func (k *appWindowKeys) drawComposition(c *ui.Context, box, caret ui.Rect) {
	ui.Box(c).Absolute().Left(box.X).Top(box.Y).Size(box.W, box.H).PaddingX(8).Center().Radius(5).
		Background(colWhite).Border(1, colBlueD).Shadow(0, 2, 8, -2, colMenuShade).PassThrough().Children(func() {
		ui.Text(c, k.preedit).SingleLine().FillWidth().FontSize(14).TextColor(colSessTitle).PassThrough()
	})
	ui.Box(c).Absolute().Left(caret.X).Top(caret.Y+5).Size(1, 16).Background(colBlueD).PassThrough()
}
