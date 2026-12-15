package desktopui

import (
	"time"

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
		s.OnCaptureMouse(false)
		s.mouse.notice = ""
		// A native WM_INPUT failure can bypass the UI event loop. Restore
		// the pointer and overlays without waiting for another full build.
		s.inputServices.Invalidate()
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

func (s *Session) updateDesktopMouse(c *ui.Context, canvas ui.Element) {
	m := &s.mouse
	if s.OnCaptureMouse == nil {
		return
	}
	if m.policy == mouseSmart && !m.until.IsZero() {
		if left := time.Until(m.until); left > 0 {
			c.After(left)
		} else {
			s.expireMouse()
		}
	}
	if !m.game() {
		s.releaseMouse()
		return
	}
	if s.inputArmed && !m.captured {
		x, y, over := canvas.PointerPosition()
		bounds := s.inputSurface.Bounds(c)
		if _, _, inside := s.inputPosition(bounds.W, bounds.H, x, y); over && inside && canvas.Hovered() {
			s.startMouse()
		}
	}
	if m.captured {
		canvas.Cursor(ui.CursorNone)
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
	s.OnInput(SessionInput{Event: ui.InputEvent{Kind: ui.InputPointerMove, Pointer: ui.PointerMouse, Button: -1}, Inside: true, Rel: true, DX: dx, DY: dy})
}

func (s *Session) desktopMouseHint(c *ui.Context) {
	if s.OnCaptureMouse == nil || !s.acceptsInput() {
		return
	}
	m := &s.mouse
	text := ""
	if left := time.Until(m.noticeUntil); left > 0 && m.notice != "" {
		text = m.notice
		c.After(left)
	} else if !m.captured && m.game() {
		text = "单击画面进入游戏视角  ·  Shift + Esc 释放鼠标"
	}
	if text != "" {
		ui.Row(c).Absolute().Top(16).Left(0).Right(0).Justify(ui.Center).PassThrough().Children(func() {
			ui.Row(c).Padding(7, 14).Radius(16).Background(colStatLayer).PassThrough().Children(func() {
				ui.Text(c, text).FontSize(12).TextColor(colWhite).SingleLine().PassThrough()
			})
		})
	}
}
