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
	
	result := strings.Join(mods, "+")
	if result != "" {
		result += "+"
	}
	result += key
	return result, nil
}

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
	var key ui.Key
	switch keyStr {
	case "F":
		key = ui.KeyF
	case "Right":
		key = ui.KeyRight
	case "M":
		key = ui.KeyM
	case "Q":
		key = ui.KeyQ
	default:
		return 0, 0, fmt.Errorf("不支持的按键: %s", keyStr)
	}
	
	return mods, key, nil
}
