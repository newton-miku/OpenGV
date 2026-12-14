package host

import (
	"time"

	"opengv/internal/proto"
	"opengv/internal/winapi"
)

// Only the video worker owns the detector. No process names, titles, handles
// or pointer positions are sent to the controller. A fullscreen window or a
// cursor hidden while typing/watching video is not enough to infer a lock.
type desktopMouseScene struct {
	tag                            string
	checked                        bool
	window                         uintptr
	candidate, lastLock, awayUntil time.Time
	relative                       bool
	next, sent                     time.Time
	reported                       uint32
}

func (m *desktopMouseScene) observe(now time.Time, p winapi.HiddenPointer, target proto.InputEvent, w, h int) {
	if p.Window == 0 || p.Window != m.window {
		m.window, m.relative = p.Window, false
		m.candidate, m.lastLock, m.awayUntil = time.Time{}, time.Time{}, time.Time{}
		target = proto.InputEvent{} // don't credit a motion sent to the previous foreground app
	}
	if p.Window == 0 {
		return // show the free pointer immediately, especially in pause menus
	}
	// Widely separated samples cannot establish a sustained lock.
	if !m.relative && now.Sub(m.lastLock) > 300*time.Millisecond {
		m.candidate, m.lastLock = time.Time{}, time.Time{}
	}
	// A game may continually warp back to its client center instead of
	// restricting the OS pointer. Require evidence that an actual absolute
	// move away from the center was undone. A stationary center doesn't count.
	if target.Type == proto.InMouseAbs {
		dx := int(int64(target.P1)*int64(w-1)/65535) - p.CenterX
		dy := int(int64(target.P2)*int64(h-1)/65535) - p.CenterY
		m.awayUntil = time.Time{}
		if dx < -12 || dx > 12 || dy < -12 || dy > 12 {
			// The game can recenter on its next frame, after this sample.
			m.awayUntil = now.Add(120 * time.Millisecond)
		} else if !m.relative && !p.Confined {
			// The controller itself moved here, not the game.
			m.lastLock = time.Time{}
		}
	}
	if p.Confined || p.Centered && (now.Before(m.awayUntil) || !m.lastLock.IsZero()) {
		m.lastLock = now
	}
	if !p.Confined && (!p.Centered || m.lastLock.IsZero()) {
		m.candidate = time.Time{}
		// A pointer can be briefly off center between two game frames.
		if now.Sub(m.lastLock) >= 150*time.Millisecond {
			m.relative, m.lastLock = false, time.Time{}
		}
		return
	}
	if m.candidate.IsZero() {
		m.candidate = now
	}
	if now.Sub(m.candidate) >= 65*time.Millisecond {
		m.relative = true
	}
}

// updateMouseScene samples at most once per 32 ms, even for 240 Hz capture.
// Ordinary desktop use generates no extra traffic. Renew a live hint once a
// second so the controller can abandon it if the host or transport stalls.
func (s *session) updateMouseScene(now time.Time) bool {
	m := &s.mouseScene
	if !s.smartMouse || s.watchOnly || now.Before(m.next) {
		return false
	}
	m.next = now.Add(32 * time.Millisecond)
	s.inputMu.Lock()
	d := s.inputDisplay
	active := s.canInjectLocked() && s.inputOwner == (proto.WindowStream{}) && !s.mouseRelative
	target := s.mouseTarget
	s.mouseTarget = proto.InputEvent{}
	s.inputMu.Unlock()
	var p winapi.HiddenPointer
	if active && d.Width != 0 && d.Height != 0 {
		p = s.inputAPI().observe(int(d.X), int(d.Y), int(d.Width), int(d.Height))
	}
	m.observe(now, p, target, int(d.Width), int(d.Height))
	var display uint32
	if m.relative {
		display = uint32(s.dispIdx + 1)
		if !m.checked && s.gameLayout.Load() {
			m.checked = true
			m.tag = windowGameTag(m.window)
		}
	} else {
		m.tag = ""
		m.checked = false
	}
	return display != m.reported || display != 0 && now.Sub(m.sent) >= time.Second
}
