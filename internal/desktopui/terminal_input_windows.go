package desktopui

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The terminal has no local text store, even for IME. An empty marked
// range tells MyGo that candidate keys belong to the IME, without keeping
// the preedit, the committed characters, or any surrounding text.
type terminalInputClient struct {
	pane      *terminalPane
	cell      float32
	composing bool
}

func (c *terminalInputClient) ReadOnly() bool {
	return c.pane.OnInput == nil || !c.pane.normalStatus() || c.pane.copying.Peek()
}

func (c *terminalInputClient) NoInputMethod() bool { return c.ReadOnly() }

func (*terminalInputClient) TextForRange(ui.TextInputRange) (string, ui.TextInputRange) {
	return "", ui.TextInputRange{}
}

func (*terminalInputClient) Selection() ui.TextInputSelection { return ui.TextInputSelection{} }

func (c *terminalInputClient) MarkedRange() (ui.TextInputRange, bool) {
	return ui.TextInputRange{}, c.composing
}

func (c *terminalInputClient) SetMarkedText(_ *ui.TextInputRange, text string, _ ui.TextInputRange) {
	c.composing = text != "" && !c.ReadOnly()
}

func (c *terminalInputClient) UnmarkText() { c.composing = false }

func (c *terminalInputClient) ReplaceText(_ *ui.TextInputRange, text string) {
	c.UnmarkText()
	if !c.ReadOnly() && terminalPlainText(text) {
		c.pane.sendInput(text)
	}
}

// Only explicit key events may submit or send terminal control bytes.
// Text services can commit a whole string, just like a clipboard paste.
func terminalPlainText(text string) bool {
	return utf8.ValidString(text) && strings.IndexFunc(text, func(r rune) bool {
		return unicode.IsControl(r) || r == '\u2028' || r == '\u2029'
	}) < 0
}

func (c *terminalInputClient) BoundsForRange(r ui.TextInputRange) (ui.Rect, ui.TextInputRange, bool) {
	// Element-local coordinates: MyGo adds its position and scroll offset.
	return ui.Rect{W: c.cell, H: terminalLineHeight}, r, true
}

func (*terminalInputClient) IndexForPoint(ui.Point) (int, bool) { return 0, false }

func (v *terminalPane) immediateInput(cell float32) ui.Element {
	client := &terminalInputClient{pane: v, cell: cell}
	ui.Watch(func() bool {
		revision()
		return v.copying.Get() || client.ReadOnly()
	}, func(blocked, _ bool) {
		if blocked {
			client.UnmarkText()
		}
	})
	// Keep the IME target mounted even while the remote cursor is hidden.
	// The selectable document underneath receives all pointer events.
	size := ui.Current().Size()
	return ui.Box().TextInputClient(client).OnKey(client.key).PassThrough(true).Style(
		s.Position(s.Absolute), s.Width(cell), s.Height(terminalLineHeight),
		s.Left(func() float32 {
			revision()
			return min(max(0, size.Get().Width-cell), float32(max(0, v.CursorColumn))*cell)
		}),
		s.Top(func() float32 {
			revision()
			return float32(min(len(v.Lines), max(0, v.CursorRow))) * terminalLineHeight
		}),
		s.Background(func() s.Color {
			revision()
			if !v.copying.Get() && v.normalStatus() && v.CursorVisible && v.CursorRow >= 0 && v.CursorRow <= len(v.Lines) &&
				v.CursorColumn >= 0 && v.CursorColumn < int(size.Get().Width/cell) {
				return s.RGBA(220, 220, 220, .55)
			}
			return s.Transparent
		}))
}

// A key we handled stays consumed even if the controller declined it.
// A failed enqueue may have changed the controller's connection status.
func (v *terminalPane) sendInput(text string) {
	if text != "" && v.OnInput != nil && v.normalStatus() && !v.OnInput(text) {
		Refresh()
	}
}

func (c *terminalInputClient) key(k ui.KeyEvent) bool {
	v := c.pane
	if k.Mods&(ui.Alt|ui.Super) != 0 {
		return false // Keep system shortcuts and AltGr with Windows.
	}
	if c.composing {
		// Candidate selection and cancellation (including Ctrl shortcuts)
		// belong entirely to the IME until it commits or unmarks.
		return false
	}
	switch {
	case k.Key == ui.KeyPageUp || k.Key == ui.KeyPageDown:
		if v.scroll.MaxY() > 0 {
			v.copyKey(k)
		}
		return true
	case k.Key == ui.KeyC && k.Mods == ui.Ctrl:
		v.interrupt()
		return true
	case k.Key == ui.KeyC && k.Mods == ui.Ctrl|ui.Shift || k.Key == ui.KeyInsert && k.Mods == ui.Ctrl:
		// A local copy shortcut without a selection is a no-op, not a
		// modified Insert sequence for the remote terminal.
		return true
	case k.Key == ui.KeyV && (k.Mods == ui.Ctrl || k.Mods == ui.Ctrl|ui.Shift) ||
		k.Key == ui.KeyInsert && k.Mods == ui.Shift:
		// Explicit, single-line paste only: never turn a clipboard newline
		// or control sequence into an implicit action in the shell.
		if !c.ReadOnly() {
			if text := ui.Current().Clipboard().Text(); terminalPlainText(text) {
				v.sendInput(text)
			}
		}
		return true
	}
	seq := terminalKeySequence(k)
	if seq == "" {
		// Printable keys (including space) come once, as WM_CHAR or an
		// IME commit in ReplaceText. Do not derive characters from VKs.
		return false
	}
	if !c.ReadOnly() {
		v.sendInput(seq)
	}
	return true
}

func terminalKeySequence(k ui.KeyEvent) string {
	if k.Mods == ui.Ctrl {
		switch {
		case k.Key >= ui.KeyA && k.Key <= ui.KeyZ:
			return string(rune(1 + k.Key - ui.KeyA))
		case k.Key == ui.KeyBackspace:
			return "\x08"
		}
	}
	switch k.Key {
	case ui.KeyEnter:
		return "\r"
	case ui.KeyEscape:
		return "\x1b"
	case ui.KeyBackspace:
		return "\x7f"
	case ui.KeyTab:
		if k.Mods&ui.Shift != 0 {
			return "\x1b[Z"
		}
		return "\t"
	}

	// VT cursor and editing keys. The CSI modifier parameter is one
	// plus the Shift (1) and Control (4) bits.
	var suffix string
	switch k.Key {
	case ui.KeyUp:
		suffix = "A"
	case ui.KeyDown:
		suffix = "B"
	case ui.KeyRight:
		suffix = "C"
	case ui.KeyLeft:
		suffix = "D"
	case ui.KeyHome:
		suffix = "H"
	case ui.KeyEnd:
		suffix = "F"
	case ui.KeyInsert:
		suffix = "2~"
	case ui.KeyDelete:
		suffix = "3~"
	default:
		return ""
	}
	if k.Mods == 0 {
		return "\x1b[" + suffix
	}
	mod := 1
	if k.Mods&ui.Shift != 0 {
		mod++
	}
	if k.Mods&ui.Ctrl != 0 {
		mod += 4
	}
	if len(suffix) == 2 {
		return fmt.Sprintf("\x1b[%c;%d~", suffix[0], mod)
	}
	return fmt.Sprintf("\x1b[1;%d%s", mod, suffix)
}
