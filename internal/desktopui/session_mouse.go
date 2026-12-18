package desktopui

import (
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type mousePolicy int

const (
	mouseSmart mousePolicy = iota // zero value: no configuration required
	mouseDesktop
	mouseGame
)

var mousePolicies = []string{"智能", "桌面", "游戏"}

type desktopMouse struct {
	policy                           mousePolicy
	supported                        bool
	until                            time.Time // renewed only by a fresh report for the selected screen
	captured, swallowClick, fallback bool
	gameButtons                      uint8 // releases must not reposition the pointer after a mode change
	notice                           string
	noticeUntil                      time.Time

	// The same canvas can own more than one Windows mouse button.
	buttons                   uint8
	x, y                      float32
	over, positioned, pending bool
	invalidate                func()
}

// SetMouseScene is a hint, never permission to acquire input. Only a clicked,
// focused desktop canvas can act on it; application windows never receive it.
func (s *Session) SetMouseScene(supported bool, until time.Time) {
	m := &s.mouse
	// A late report can arrive before the UI processes the previous timer.
	s.expireMouse()
	m.supported = supported
	if !supported {
		until = time.Time{}
	}
	if until.IsZero() && m.policy == mouseSmart {
		m.fallback = false
		s.releaseMouse()
	}
	m.until = until
}

func (s *Session) setMousePolicy(policy mousePolicy) {
	// An explicit re-selection can retry a failed device on the next click.
	if s.mouse.policy != policy || s.mouse.fallback {
		s.ResetInput()
		s.mouse.policy = policy
		s.mouse.fallback = false
		s.mouse.notice = ""
	}
}

func (m *desktopMouse) held() bool { return m.buttons != 0 }

func (m *desktopMouse) game() bool {
	return !m.fallback && (m.policy == mouseGame ||
		m.policy == mouseSmart && !m.until.IsZero() && time.Now().Before(m.until))
}

func (m *desktopMouse) flash(text string) {
	m.notice, m.noticeUntil = text, time.Now().Add(2400*time.Millisecond)
}

func (s *Session) releaseMouse() {
	if s.mouse.captured {
		s.mouse.captured = false
		if s.OnCaptureMouse != nil {
			s.OnCaptureMouse(false)
		}
		s.mouse.notice = ""
		// A native WM_INPUT failure can bypass the UI event loop. Restore
		// the pointer and overlays without waiting for another full build.
		if s.mouse.invalidate != nil {
			s.mouse.invalidate()
		}
	}
}

func (s *Session) startMouse() {
	if !s.OnCaptureMouse(true) {
		s.MouseUnavailable()
		return
	}
	s.mouse.captured = true
	s.mouse.flash("游戏视角  ·  Shift + Esc 释放鼠标")
}

// MouseUnavailable falls back for this scene, not once per incoming frame.
// Disarm so a failed acquisition cannot turn the user's click into a shot.
func (s *Session) MouseUnavailable() {
	s.ResetInput()
	s.mouse.fallback = true
	s.mouse.flash("当前设备无法捕获相对移动，已恢复桌面指针")
}

func (s *Session) expireMouse() bool {
	m := &s.mouse
	if m.captured && m.policy == mouseSmart && !m.until.IsZero() && time.Until(m.until) <= 0 {
		s.ResetInput()
		m.flash("远端状态未更新，已释放鼠标")
		return true
	}
	return false
}

// Re-evaluate a scene change against the retained canvas. Only a primary
// click can arm it. A pointer over the title bar or letterbox cannot lock it.
func (s *Session) updateDesktopMouse() {
	m := &s.mouse
	if s.OnCaptureMouse == nil {
		s.releaseMouse()
		return
	}
	if m.policy == mouseSmart && !m.until.IsZero() {
		if left := time.Until(m.until); left > 0 {
			until := m.until
			ui.OnCleanup(ui.Current().After(left, func() {
				if m.until == until && m.policy == mouseSmart {
					s.expireMouse()
					Refresh()
				}
			}))
		} else if s.expireMouse() {
			Refresh()
			return
		}
	}
	if !m.game() {
		s.releaseMouse()
		return
	}
	s.captureUnderPointer()
}

// A move can precede a press in the same input batch. Delay hover-only
// capture until it drains, so an acquisition click never fires a shot.
func (s *Session) captureUnderPointer() {
	m := &s.mouse
	if m.captured || !m.over || !m.positioned || !s.inputArmed || !s.acceptsInput() ||
		!s.inputSurface.Focused() || s.OnCaptureMouse == nil || !m.game() {
		return
	}
	bounds := s.inputSurface.Bounds()
	if _, _, inside := s.inputPosition(bounds.W, bounds.H, m.x, m.y); inside {
		s.startMouse()
		Refresh()
	}
}

// RawMouse is the only source of relative motion. Neither DIP scaling nor
// legacy WM_MOUSEMOVE contributes to it. The callback is UI-thread only.
func (s *Session) RawMouse(dx, dy int32) {
	if !s.mouse.captured || dx == 0 && dy == 0 {
		return
	}
	if !s.inputArmed || !s.acceptsInput() || !s.mouse.game() {
		s.ResetInput()
		return
	}
	s.OnInput(SessionInput{Event: ui.InputEvent{Kind: InputPointerMove, Pointer: ui.PointerMouse, Button: -1}, Inside: true, Rel: true, DX: dx, DY: dy})
}

func (s *Session) desktopMouseHint() {
	c := ui.Current()
	if s.OnCaptureMouse == nil || !s.acceptsInput() {
		return
	}
	m := &s.mouse
	text := ""
	if left := time.Until(m.noticeUntil); left > 0 && m.notice != "" {
		text = m.notice
		ui.OnCleanup(c.After(left, func() { m.notice = ""; Refresh() }))
	} else if !m.captured && m.game() {
		text = "单击画面进入游戏视角  ·  Shift + Esc 释放鼠标"
	}
	if text != "" {
		ui.Row().Style(style.Position(style.Absolute), style.Top(16), style.Left(0), style.Right(0), style.Justify(style.Center)).PassThrough(true).Children(func() {
			ui.Row().Style(style.Padding(7, 14), style.Radius(16), style.Background(colStatLayer)).PassThrough(true).Children(func() {
				ui.Text(text).Style(style.FontSize(12), style.TextColor(colWhite), style.SingleLine(true)).PassThrough(true)
			})
		})
	}
}
