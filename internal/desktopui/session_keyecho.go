package desktopui

import (
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// keyEchoHold is how long a forwarded combination stays on screen. The video
// can use paint-only updates, so schedule a rebuild to clear the label.
const keyEchoHold = 1500 * time.Millisecond

var keyEchoNames = map[ui.Key]string{
	ui.KeyEnter:        "Enter",
	ui.KeyEscape:       "Esc",
	ui.KeyBackspace:    "Backspace",
	ui.KeyTab:          "Tab",
	ui.KeySpace:        "Space",
	ui.KeyDelete:       "Delete",
	ui.KeyInsert:       "Insert",
	ui.KeyHome:         "Home",
	ui.KeyEnd:          "End",
	ui.KeyPageUp:       "PageUp",
	ui.KeyPageDown:     "PageDown",
	ui.KeyLeft:         "←",
	ui.KeyRight:        "→",
	ui.KeyUp:           "↑",
	ui.KeyDown:         "↓",
	ui.KeyMinus:        "-",
	ui.KeyEqual:        "=",
	ui.KeyComma:        ",",
	ui.KeyPeriod:       ".",
	ui.KeySlash:        "/",
	ui.KeySemicolon:    ";",
	ui.KeyQuote:        "'",
	ui.KeyBracketLeft:  "[",
	ui.KeyBracketRight: "]",
	ui.KeyBackslash:    "\\",
	ui.KeyBackquote:    "`",
	ui.KeyContextMenu:  "Menu",
	ui.KeyF1:           "F1",
	ui.KeyF2:           "F2",
	ui.KeyF3:           "F3",
	ui.KeyF4:           "F4",
	ui.KeyF5:           "F5",
	ui.KeyF6:           "F6",
	ui.KeyF7:           "F7",
	ui.KeyF8:           "F8",
	ui.KeyF9:           "F9",
	ui.KeyF10:          "F10",
	ui.KeyF11:          "F11",
	ui.KeyF12:          "F12",
}

// keyEchoCodes names a key that carries no character, so that a modifier press
// on its own still shows what the peer receives.
var keyEchoCodes = map[ui.KeyCode]string{
	ui.CodeControlLeft:  "Ctrl",
	ui.CodeControlRight: "Ctrl",
	ui.CodeShiftLeft:    "Shift",
	ui.CodeShiftRight:   "Shift",
	ui.CodeAltLeft:      "Alt",
	ui.CodeAltRight:     "Alt",
	ui.CodeSuperLeft:    "Win",
	ui.CodeSuperRight:   "Win",
}

// keyEchoName is the label of one key, empty for a key the client cannot name.
func keyEchoName(k ui.Key) string {
	if name, ok := keyEchoNames[k]; ok {
		return name
	}
	switch {
	case k >= ui.KeyA && k <= ui.KeyZ:
		return string(rune('A' + int(k-ui.KeyA)))
	case k >= ui.Key0 && k <= ui.Key9:
		return string(rune('0' + int(k-ui.Key0)))
	}
	return ""
}

// keyEchoLabel renders a key event as the combination it sends, such as
// Ctrl+Shift+M. It is empty when the key has no name, so the overlay never shows
// a placeholder for a key it cannot describe.
func keyEchoLabel(ev ui.InputEvent) string {
	name := keyEchoName(ev.Key)
	if name == "" && ev.Code != ui.CodeUnknown {
		name = keyEchoCodes[ev.Code]
	}
	if name == "" {
		return ""
	}
	var mods []string
	if ev.Mods&ui.Ctrl != 0 && name != "Ctrl" {
		mods = append(mods, "Ctrl")
	}
	if ev.Mods&ui.Shift != 0 && name != "Shift" {
		mods = append(mods, "Shift")
	}
	if ev.Mods&ui.Alt != 0 && name != "Alt" {
		mods = append(mods, "Alt")
	}
	if ev.Mods&ui.Super != 0 && name != "Win" {
		mods = append(mods, "Win")
	}
	if len(mods) == 0 {
		return name
	}
	return strings.Join(mods, "+") + "+" + name
}

// echoKey records the local combination accepted by the input queue.
// This is a local hint, not delivery confirmation or the remapped key.
func (s *Session) echoKey(ev ui.InputEvent) {
	if !s.KeyEcho || ev.Kind != ui.InputKeyDown {
		return
	}
	if label := keyEchoLabel(ev); label != "" {
		s.echoText, s.echoAt = label, time.Now()
	}
}

// keyEchoActive reports whether the overlay still has time to run.
func (s *Session) keyEchoActive(now time.Time) bool {
	return s.KeyEcho && s.echoText != "" && now.Sub(s.echoAt) < keyEchoHold
}

// keyEchoLayer draws the last accepted local combination over the bottom of
// the video. It passes clicks through to the canvas underneath.
func (s *Session) keyEchoLayer() {
	c := ui.Current()
	now := time.Now()
	if !s.keyEchoActive(now) {
		return
	}
	at := s.echoAt
	ui.OnCleanup(c.After(at.Add(keyEchoHold).Sub(now), func() {
		if s.echoAt == at {
			s.echoText = ""
			Refresh()
		}
	}))
	ui.Row().Style(style.Position(style.Absolute), style.Left(0), style.Right(0), style.Bottom(14), style.Justify(style.Center)).PassThrough(true).Children(func() {
		ui.Row().Style(style.Padding(7, 14), style.Radius(8), style.Background(colStatLayer)).PassThrough(true).Children(func() {
			ui.Text(s.echoText).Style(style.FontSize(14), style.TextColor(colWhite), style.SingleLine(true)).PassThrough(true)
		})
	})
}
