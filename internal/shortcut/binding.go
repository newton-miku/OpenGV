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

type Bindings struct {
	Fullscreen   string `json:"fullscreen"`
	NextDisplay  string `json:"next_display"`
	ControlBar   string `json:"control_bar"`
	Disconnect   string `json:"disconnect"`
}

func Defaults() Bindings {
	return Bindings{
		Fullscreen:   "Ctrl+Alt+F",
		NextDisplay:  "Ctrl+Alt+Right",
		ControlBar:   "Ctrl+Shift+M",
		Disconnect:   "Ctrl+Q",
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
	"F":          ui.KeyF,
	"F1":         ui.KeyF1,
	"F2":         ui.KeyF2,
	"F3":         ui.KeyF3,
	"F4":         ui.KeyF4,
	"F5":         ui.KeyF5,
	"F6":         ui.KeyF6,
	"F7":         ui.KeyF7,
	"F8":         ui.KeyF8,
	"F9":         ui.KeyF9,
	"F10":        ui.KeyF10,
	"F11":        ui.KeyF11,
	"F12":        ui.KeyF12,
	// Letters (A–Z)
	"A":  ui.KeyA,
	"B":  ui.KeyB,
	"C":  ui.KeyC,
	"D":  ui.KeyD,
	"E":  ui.KeyE,
	"G":  ui.KeyG,
	"H":  ui.KeyH,
	"I":  ui.KeyI,
	"J":  ui.KeyJ,
	"K":  ui.KeyK,
	"L":  ui.KeyL,
	"M":  ui.KeyM,
	"N":  ui.KeyN,
	"O":  ui.KeyO,
	"P":  ui.KeyP,
	"Q":  ui.KeyQ,
	"R":  ui.KeyR,
	"S":  ui.KeyS,
	"T":  ui.KeyT,
	"U":  ui.KeyU,
	"V":  ui.KeyV,
	"W":  ui.KeyW,
	"X":  ui.KeyX,
	"Y":  ui.KeyY,
	"Z":  ui.KeyZ,
	// Numbers (0–9)
	"0":  ui.Key0,
	"1":  ui.Key1,
	"2":  ui.Key2,
	"3":  ui.Key3,
	"4":  ui.Key4,
	"5":  ui.Key5,
	"6":  ui.Key6,
	"7":  ui.Key7,
	"8":  ui.Key8,
	"9":  ui.Key9,
	// Navigation keys
	"Left":       ui.KeyLeft,
	"Right":      ui.KeyRight,
	"Up":         ui.KeyUp,
	"Down":       ui.KeyDown,
	"Home":       ui.KeyHome,
	"End":        ui.KeyEnd,
	"PageUp":     ui.KeyPageUp,
	"PageDown":   ui.KeyPageDown,
	// Control keys
	"Enter":      ui.KeyEnter,
	"Escape":     ui.KeyEscape,
	"Tab":        ui.KeyTab,
	"Space":      ui.KeySpace,
	"Delete":     ui.KeyDelete,
	"Backspace":  ui.KeyBackspace,
	"Insert":     ui.KeyInsert,
	// Symbols
	"Minus":      ui.KeyMinus,
	"Equal":      ui.KeyEqual,
	"Comma":      ui.KeyComma,
	"Period":     ui.KeyPeriod,
	"Slash":      ui.KeySlash,
	"Semicolon":  ui.KeySemicolon,
	"Quote":      ui.KeyQuote,
	"BracketLeft":  ui.KeyBracketLeft,
	"BracketRight": ui.KeyBracketRight,
	"Backslash":  ui.KeyBackslash,
	"Backquote":  ui.KeyBackquote,
}

func Canonical(raw string) (string, error) {
	parts := strings.Split(strings.TrimSpace(raw), "+")
	if len(parts) == 0 {
		return "", fmt.Errorf("快捷键格式错误")
	}
	
	var mods []string
	var key string
	
	for i, p := range parts {
		p = strings.TrimSpace(p)
		switch p {
		case "Ctrl":
			mods = append(mods, "Ctrl")
		case "Alt":
			mods = append(mods, "Alt")
		case "Shift":
			mods = append(mods, "Shift")
		default:
			if i != len(parts)-1 {
				return "", fmt.Errorf("无效的快捷键组件: %s", p)
			}
			key = p
		}
	}
	
	if key == "" {
		return "", fmt.Errorf("快捷键必须包含键")
	}
	
	// Validate that the key is supported
	if _, ok := supportedKeys[key]; !ok {
		return "", fmt.Errorf("不支持的按键: %s (支持: F/F1-F12/A-Z/0-9/Left/Right/Up/Down/Home/End/PageUp/PageDown/Enter/Escape/Tab/Space/Delete/Backspace/Insert/Minus/Equal/Comma/Period/Slash/Semicolon/Quote)", key)
	}
	
	result := strings.Join(mods, "+")
	if result != "" {
		result += "+"
	}
	result += key
	return result, nil
}

// ParseToMyGo converts a canonical shortcut string to MyGo ui.Modifiers and ui.Key.
// This is the cross-platform bridge between user-facing shortcut strings and MyGo's keyboard API.
func ParseToMyGo(canonical string) (ui.Modifiers, ui.Key, error) {
	parts := strings.Split(canonical, "+")
	var mods ui.Modifiers
	
	for i := 0; i < len(parts)-1; i++ {
		switch parts[i] {
		case "Ctrl":
			mods |= ui.Ctrl
		case "Alt":
			mods |= ui.Alt
		case "Shift":
			mods |= ui.Shift
		}
	}
	
	if len(parts) == 0 {
		return 0, 0, fmt.Errorf("快捷键为空")
	}
	
	keyStr := parts[len(parts)-1]
	key, ok := supportedKeys[keyStr]
	if !ok {
		return 0, 0, fmt.Errorf("不支持的按键: %s", keyStr)
	}
	
	return mods, key, nil
}
