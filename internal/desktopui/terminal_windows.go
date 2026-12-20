package desktopui

import (
	"fmt"
	"math"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"golang.org/x/sys/windows"
)

const (
	terminalLineHeight   = 16
	terminalHistoryLimit = 100
)

// Some legacy cmd.exe hosts send code page 936. Decode each line separately
// so that a partial multi-byte character cannot affect earlier output. Never
// rewrite the controller's bytes or apply this fallback to submitted input.
func terminalText(line string) string {
	if utf8.ValidString(line) {
		return line
	}
	src := []byte(line)
	dst := make([]uint16, len(src))
	n, err := windows.MultiByteToWideChar(936, 0, &src[0], int32(len(src)), &dst[0], int32(len(dst)))
	if err != nil {
		return strings.ToValidUTF8(line, "\uFFFD")
	}
	return string(utf16.Decode(dst[:n]))
}

type terminalScreen struct {
	text, partial string
	immediate     bool
}

// One retained input per window. The selectable document can be replaced
// independently of the draft, its caret, and any pending IME composition.
type terminalPane struct {
	*Terminal
	screen        *ui.Signal[*terminalScreen]
	copying       *ui.Signal[bool]
	scroll        *ui.ScrollState
	document      ui.Element
	input         ui.Element
	editor        *ui.TextInputElement
	historyOffset int
	draft         string
}

func (t *Terminal) normalStatus() bool { return t.Status == "" || t.Status == "已连接" }
func (t *Terminal) ready() bool        { return (t.OnInput != nil || t.OnSubmit != nil) && t.normalStatus() }

func (t *Terminal) terminalView() {
	v := &terminalPane{
		Terminal: t, screen: ui.NewSignal(&terminalScreen{}),
		copying: ui.NewSignal(false), scroll: ui.NewScrollState(),
	}
	ctx := ui.Current()
	// NSimSun gives CJK and ASCII exact 16/8 DIP cells on Chinese Windows.
	// Measure the actual face, including the fallback on other installs.
	font := s.Of(s.Font("NSimSun, Consolas, monospace, Microsoft YaHei UI, SimSun"), s.FontSize(16),
		s.FixedLineHeight(terminalLineHeight), s.BreakAll(true))
	cell := max(1, ctx.ShapeText("0", font, 0).Width)
	fg := s.RGB(204, 204, 204)
	ui.Watch(revision, func(_, _ uint64) {
		if !v.copying.Peek() && !v.document.Selecting() {
			v.follow()
		}
	})
	ui.Watch(ctx.Size().Get, func(_, _ ui.Size) {
		if !v.copying.Peek() {
			v.scroll.ScrollTo(0, math.MaxFloat32)
		}
	})
	ui.Watch(func() [2]int {
		// A controller may install OnResize only once the session opens.
		// Report the current grid then, even if the window hasn't moved.
		revision()
		if t.OnResize == nil {
			return [2]int{}
		}
		size := ctx.Size().Get()
		return [2]int{int(size.Width / cell), int(size.Height / terminalLineHeight)}
	}, func(grid, _ [2]int) {
		if t.OnResize != nil && grid[0] > 0 && grid[1] > 0 {
			t.OnResize(grid[0], grid[1])
		}
	})

	// Use the same shaper for the document and for the start of the editor.
	// A prompt may contain CJK text, trailing spaces or wrap over several rows.
	type position struct{ left, extra float32 }
	prompt := ui.NewMemo(func() position {
		screen := v.screen.Get()
		if screen.immediate || screen.partial == "" {
			return position{}
		}
		width := ctx.Size().Get().Width
		partial := screen.partial
		// DirectWrite trims trailing spaces. Measure those cells and the
		// caret with visible glyphs, never added to the selectable text.
		trimmed := strings.TrimRight(partial, " ")
		probe := ctx.ShapeText(trimmed+strings.Repeat("0", len(partial)-len(trimmed)+1), font, width)
		x, _, _ := probe.Caret(len(probe.Runes) - 1)
		actual := ctx.ShapeText(partial, font, width)
		extra := max(0, len(probe.Lines)-len(actual.Lines))
		return position{left: x, extra: float32(extra) * terminalLineHeight}
	})
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.RGB(12, 12, 12)),
		font, s.TextColor(fg), s.SelectionColor(s.RGB(38, 79, 120))).Children(func() {
		ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Scrollbars(false).TrackScroll(v.scroll).
			OnScroll(v.wheel).OnClick(v.resume).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.NoShrink(true)).Children(func() {
				ui.Dynamic(func() {
					screen := v.screen.Get()
					v.document = ui.Column().Style(s.Width(s.Fill), s.MinHeight(terminalLineHeight),
						s.MarginBottom(func() float32 { return prompt.Get().extra })).
						FocusRing(false).OnKey(v.copyKey).Selectable()
					v.document.Children(func() {
						// A VT snapshot is already broken into terminal rows.
						ui.Text(screen.text).Style(font, s.Width(s.Fill), s.NoWrap(screen.immediate))
					})
					v.watchSelection()
				})
				ui.DynamicOn(func() bool { return v.screen.Get().immediate }, func(immediate bool) {
					v.historyOffset, v.draft = 0, ""
					if immediate {
						v.editor = nil
						v.input = v.immediateInput(cell)
					} else {
						v.editor = ui.TextInputBase(editSignal(&t.Input))
						v.editor.ReadOnly(func() bool { revision(); return !t.ready() || t.OnInput != nil }).
							OnPaste(func(text string) bool { return !terminalPlainText(text) }).
							OnTextKey(v.editKey).OnSubmit(v.submit).Style(font, s.TextColor(fg), s.CaretColor(fg), s.CaretWidth(cell),
							s.Position(s.Absolute), s.Bottom(0), s.Left(func() float32 { return prompt.Get().left }), s.Right(0),
							s.Height(terminalLineHeight), s.Padding(0), s.BorderWidth(0))
						v.input = v.editor.Element
					}
					v.input.Key("terminal-input").Label("终端输入").FocusRing(false).AutoFocus(ui.FocusOptions{PreventScroll: true})
					ui.Watch(v.input.Focused, func(focused, _ bool) {
						if focused && v.copying.Peek() {
							v.resume()
						}
					})
				})
			})
		})
		// Keep transport state outside the selectable remote document.
		ui.Show(func() bool { revision(); return !t.normalStatus() }, func() {
			ui.Text(func() string { revision(); return t.Status }).Role(ui.RoleStatus).
				Style(s.Width(s.Fill), s.Height(22), s.NoShrink(true), s.Padding(3, 8), s.SingleLine(true),
					s.Font("Microsoft YaHei UI, Segoe UI"), s.FontSize(12), s.TextColor(s.RGB(255, 217, 140)), s.Background(s.RGB(40, 38, 32)))
		})
		ui.Show(v.copying, v.copyBadge)
	})
}

// Freeze the displayed document during scrollback: arrivals and eviction of
// old lines in the controller must not move the selection under the user.
func (v *terminalPane) follow() {
	var b strings.Builder
	for _, line := range v.Lines {
		b.WriteString(terminalText(line))
		b.WriteByte('\n')
	}
	partial := terminalText(v.Partial)
	b.WriteString(partial)
	next := terminalScreen{text: b.String(), partial: partial, immediate: v.OnInput != nil}
	// A new document clears the old selection on exit from copy mode.
	if *v.screen.Peek() != next || len(v.document.SelectedTexts()) != 0 {
		v.screen.Set(&next)
	}
	v.scroll.ScrollTo(0, math.MaxFloat32)
}

func (v *terminalPane) resume() {
	v.copying.Set(false)
	v.follow()
	v.input.Focus(ui.FocusOptions{PreventScroll: true})
}

func (v *terminalPane) watchSelection() {
	doc := v.document
	type selection struct{ dragging, marked bool }
	ui.Watch(func() selection {
		return selection{doc.Selecting(), len(doc.SelectedTexts()) != 0}
	}, func(now, prev selection) {
		if now.marked {
			v.copying.Set(true)
		} else if prev.dragging && !now.dragging && v.scroll.Y() >= v.scroll.MaxY() {
			v.resume()
		}
	})
}

func (v *terminalPane) move(y float32) {
	if y >= v.scroll.MaxY() {
		if v.copying.Peek() && len(v.document.SelectedTexts()) == 0 {
			v.resume()
		} else {
			v.scroll.ScrollTo(0, math.MaxFloat32)
		}
		return
	}
	v.copying.Set(true)
	if !v.document.FocusWithin() {
		v.document.Focus(ui.FocusOptions{PreventScroll: true})
	}
	v.scroll.ScrollTo(0, max(0, y))
}

func (v *terminalPane) wheel(e ui.ScrollEvent) bool {
	// A short screen is still selectable. Scrolling up freezes even the
	// first prompt ([0/0]); scrolling down or Escape returns to live input.
	if e.DY == 0 || e.DY > 0 && !v.copying.Peek() && v.scroll.MaxY() == 0 {
		return false
	}
	v.move(v.scroll.Y() + e.DY)
	return true
}

func (v *terminalPane) page() float32 {
	return max(1, float32(int(ui.Current().Size().Get().Height/terminalLineHeight)-1)) * terminalLineHeight
}

func (v *terminalPane) copyKey(k ui.KeyEvent) bool {
	if k.Key == ui.KeyC && k.Mods == ui.Ctrl|ui.Shift || k.Key == ui.KeyInsert && k.Mods == ui.Ctrl {
		// The document is a single selectable text node. MyGo handles
		// Ctrl+C; also accept the Windows terminal copy shortcuts locally.
		if parts := v.document.SelectedTexts(); len(parts) == 1 {
			p := parts[0]
			ui.Current().Clipboard().SetText(string([]rune(p.Text)[p.Start:p.End]))
		}
		return true
	}
	switch k.Key {
	case ui.KeyTab:
		// Do not transfer focus to a live input while reading a selection.
		return true
	case ui.KeyC:
		// Selectable handles Ctrl+C first when there is a selection.
		return k.Mods == ui.Ctrl && len(v.document.SelectedTexts()) == 0 && v.interrupt()
	case ui.KeyEscape, ui.KeyEnd:
		v.resume()
	case ui.KeyHome:
		v.move(0)
	case ui.KeyPageUp:
		v.move(v.scroll.Y() - v.page())
	case ui.KeyPageDown:
		v.move(v.scroll.Y() + v.page())
	case ui.KeyUp:
		v.move(v.scroll.Y() - terminalLineHeight)
	case ui.KeyDown:
		v.move(v.scroll.Y() + terminalLineHeight)
	default:
		return false
	}
	return true
}

func (v *terminalPane) copyBadge() {
	label := s.Of(s.Background(s.RGB(193, 156, 0)), s.TextColor(s.RGB(0, 0, 0)), s.NoWrap(true),
		s.Height(terminalLineHeight), s.FixedLineHeight(terminalLineHeight))
	ui.Column().Style(s.Position(s.Absolute), s.Top(0), s.Right(0), s.Align(s.End)).Label("退出复制模式").
		OnClick(v.resume).Children(func() {
		ui.Text("[copy mode]").Style(label).PassThrough(true)
		ui.Text(func() string {
			rows := func(height float32) int { return int(math.Ceil(float64(max(0, height)) / terminalLineHeight)) }
			return fmt.Sprintf("[%d/%d]", rows(v.scroll.MaxY()-v.scroll.Y()), rows(v.scroll.MaxY()))
		}).Style(label).PassThrough(true)
	})
}

func (v *terminalPane) editKey(k ui.TextKey) bool {
	if v.OnInput != nil {
		return false
	}
	switch {
	case k.Key == ui.KeyC && k.Mods == ui.Ctrl:
		start, end := v.editor.TextSelection()
		return start == end && v.interrupt()
	case k.Key == ui.KeyPageUp || (k.Key == ui.KeyHome && k.Mods == ui.Ctrl):
		if v.scroll.MaxY() > 0 {
			v.copyKey(ui.KeyEvent{Key: k.Key})
		}
		return true
	case !v.ready() || k.Mods != 0 || (k.Key != ui.KeyUp && k.Key != ui.KeyDown):
		return false
	}

	// Offset zero is the draft, not an empty history entry.
	if v.historyOffset == 0 {
		v.draft = k.Text()
	}
	if k.Key == ui.KeyUp {
		v.historyOffset++
	} else {
		v.historyOffset--
	}
	v.historyOffset = min(len(v.History), max(0, v.historyOffset))
	text := v.draft
	if v.historyOffset > 0 {
		text = v.History[len(v.History)-v.historyOffset]
	}
	v.editor.ReplaceText(0, math.MaxInt, text)
	return true
}

func (v *terminalPane) interrupt() bool {
	if !v.ready() {
		return false
	}
	if v.OnInterrupt == nil {
		if v.OnInput == nil {
			return false
		}
		v.sendInput("\x03")
		return true
	}
	v.historyOffset, v.draft = 0, ""
	v.OnInterrupt()
	Refresh()
	return true
}

func (v *terminalPane) submit() {
	if v.copying.Peek() || v.OnInput != nil || !v.ready() || !terminalPlainText(v.Input) {
		return
	}
	v.historyOffset, v.draft = 0, ""
	if command := v.Input; strings.TrimSpace(command) != "" {
		if v.OnHistory != nil {
			v.OnHistory(command)
		} else {
			v.History = append(v.History, command)
			if len(v.History) > terminalHistoryLimit {
				v.History = v.History[len(v.History)-terminalHistoryLimit:]
			}
		}
	}
	v.OnSubmit()
	Refresh()
}
