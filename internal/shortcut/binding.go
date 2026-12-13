package shortcut

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
)

type Action int

const (
	Fullscreen Action = iota
	NextDisplay
	ControlBar
	Disconnect
	ActionCount
)

func (a Action) Label() string {
	switch a {
	case Fullscreen:
		return "切换全屏"
	case NextDisplay:
		return "切换下一个屏幕"
	case ControlBar:
		return "显示或隐藏控制栏"
	case Disconnect:
		return "断开连接"
	}
	return ""
}

// Unbound is an explicit clear; a missing or empty binding remains invalid.
const Unbound = "Unbound"

type Bindings struct {
	Fullscreen  string `json:"fullscreen"`
	NextDisplay string `json:"next_display"`
	ControlBar  string `json:"control_bar"`
	Disconnect  string `json:"disconnect"`
}

func Defaults() Bindings {
	return Bindings{
		Fullscreen:  "Ctrl+Alt+F",
		NextDisplay: "Ctrl+Alt+Right",
		ControlBar:  "Ctrl+Shift+M",
		Disconnect:  "Ctrl+Q",
	}
}

func (b Bindings) OrDefaults() Bindings {
	if b == (Bindings{}) {
		return Defaults()
	}
	return b
}

func (b Bindings) Get(a Action) string {
	switch a {
	case Fullscreen:
		return b.Fullscreen
	case NextDisplay:
		return b.NextDisplay
	case ControlBar:
		return b.ControlBar
	case Disconnect:
		return b.Disconnect
	}
	return ""
}

func (b *Bindings) Set(a Action, chord string) {
	switch a {
	case Fullscreen:
		b.Fullscreen = chord
	case NextDisplay:
		b.NextDisplay = chord
	case ControlBar:
		b.ControlBar = chord
	case Disconnect:
		b.Disconnect = chord
	}
}

func (b Bindings) Validate() error {
	seen := make(map[string]bool)
	for a := Action(0); a < ActionCount; a++ {
		chord := b.Get(a)
		if chord == Unbound {
			continue
		}
		if chord == "" {
			return fmt.Errorf("%s: 快捷键不能为空", a.Label())
		}
		canonical, err := Canonical(chord)
		if err != nil {
			return fmt.Errorf("%s: %v", a.Label(), err)
		}
		if seen[canonical] {
			return fmt.Errorf("%s: 快捷键 %s 与其他操作重复", a.Label(), chord)
		}
		seen[canonical] = true
	}
	return nil
}

// supportedKeys is the cross-platform set of keys allowed in shortcuts.
// Keys are MyGo constants that work consistently across Windows, macOS, and Linux.
var supportedKeys = map[string]ui.Key{
	// Function keys (F1–F12 work on all platforms)
	"F":   ui.KeyF,
	"F1":  ui.KeyF1,
	"F2":  ui.KeyF2,
	"F3":  ui.KeyF3,
	"F4":  ui.KeyF4,
	"F5":  ui.KeyF5,
	"F6":  ui.KeyF6,
	"F7":  ui.KeyF7,
	"F8":  ui.KeyF8,
	"F9":  ui.KeyF9,
	"F10": ui.KeyF10,
	"F11": ui.KeyF11,
	"F12": ui.KeyF12,
	// Letters (A–Z)
	"A": ui.KeyA,
	"B": ui.KeyB,
	"C": ui.KeyC,
	"D": ui.KeyD,
	"E": ui.KeyE,
	"G": ui.KeyG,
	"H": ui.KeyH,
	"I": ui.KeyI,
	"J": ui.KeyJ,
	"K": ui.KeyK,
	"L": ui.KeyL,
	"M": ui.KeyM,
	"N": ui.KeyN,
	"O": ui.KeyO,
	"P": ui.KeyP,
	"Q": ui.KeyQ,
	"R": ui.KeyR,
	"S": ui.KeyS,
	"T": ui.KeyT,
	"U": ui.KeyU,
	"V": ui.KeyV,
	"W": ui.KeyW,
	"X": ui.KeyX,
	"Y": ui.KeyY,
	"Z": ui.KeyZ,
	// Numbers (0–9)
	"0": ui.Key0,
	"1": ui.Key1,
	"2": ui.Key2,
	"3": ui.Key3,
	"4": ui.Key4,
	"5": ui.Key5,
	"6": ui.Key6,
	"7": ui.Key7,
	"8": ui.Key8,
	"9": ui.Key9,
	// Navigation keys
	"Left":     ui.KeyLeft,
	"Right":    ui.KeyRight,
	"Up":       ui.KeyUp,
	"Down":     ui.KeyDown,
	"Home":     ui.KeyHome,
	"End":      ui.KeyEnd,
	"PageUp":   ui.KeyPageUp,
	"PageDown": ui.KeyPageDown,
	// Control keys
	"Enter":     ui.KeyEnter,
	"Escape":    ui.KeyEscape,
	"Tab":       ui.KeyTab,
	"Space":     ui.KeySpace,
	"Delete":    ui.KeyDelete,
	"Backspace": ui.KeyBackspace,
	"Insert":    ui.KeyInsert,
	// Symbols
	"Minus":        ui.KeyMinus,
	"Equal":        ui.KeyEqual,
	"Comma":        ui.KeyComma,
	"Period":       ui.KeyPeriod,
	"Slash":        ui.KeySlash,
	"Semicolon":    ui.KeySemicolon,
	"Quote":        ui.KeyQuote,
	"BracketLeft":  ui.KeyBracketLeft,
	"BracketRight": ui.KeyBracketRight,
	"Backslash":    ui.KeyBackslash,
	"Backquote":    ui.KeyBackquote,
}

// parse accepts the same text in settings, stored preferences and event dispatch.
// Return the modifier mask, not a token list: their spelling order is immaterial.
func parse(raw string) (ui.Modifiers, string, error) {
	var mods ui.Modifiers
	for {
		part, rest, more := strings.Cut(raw, "+")
		part = strings.TrimSpace(part)
		if !more {
			if _, ok := supportedKeys[part]; !ok {
				return 0, "", fmt.Errorf("不支持的按键：%q", part)
			}
			return mods, part, nil
		}
		var bit ui.Modifiers
		switch part {
		case "Ctrl":
			bit = ui.Ctrl
		case "Alt":
			bit = ui.Alt
		case "Shift":
			bit = ui.Shift
		default:
			return 0, "", fmt.Errorf("无效的修饰键：%q", part)
		}
		if mods&bit != 0 {
			return 0, "", fmt.Errorf("修饰键 %s 重复", part)
		}
		mods |= bit
		raw = rest
	}
}

func Canonical(raw string) (string, error) {
	mods, key, err := parse(raw)
	if err != nil {
		return "", err
	}
	return formatChord(mods, key), nil
}

// Both display and recording use the same modifier order.
func formatChord(mods ui.Modifiers, key string) string {
	prefix := ""
	if mods&ui.Ctrl != 0 {
		prefix += "Ctrl+"
	}
	if mods&ui.Alt != 0 {
		prefix += "Alt+"
	}
	if mods&ui.Shift != 0 {
		prefix += "Shift+"
	}
	return prefix + key
}

// Derive the recorder vocabulary from the accepted stored key names.
var keyNames = func() map[ui.Key]string {
	names := make(map[ui.Key]string, len(supportedKeys))
	for name, key := range supportedKeys {
		names[key] = name
	}
	return names
}()

// FromKey returns a canonical chord only for supported keys and modifiers.
func FromKey(mods ui.Modifiers, key ui.Key) (string, bool) {
	name, ok := keyNames[key]
	if !ok || mods &^ (ui.Ctrl|ui.Alt|ui.Shift) != 0 {
		return "", false
	}
	return formatChord(mods, name), true
}

// ParseToMyGo translates a configured chord into MyGo’s exact shortcut match.
func ParseToMyGo(raw string) (ui.Modifiers, ui.Key, error) {
	mods, name, err := parse(raw)
	if err != nil {
		return 0, 0, err
	}
	return mods, supportedKeys[name], nil
}
