package mobilelive

import (
	"context"
	"time"

	"opengv/internal/proto"
)

// The desktop receiver uses VK (scan=0), down in P3. Native mouse button
// order is 1=left, 2=right, 3=middle (not the DOM button numbering).
func inputEvent(kind string, p1, p2 int64) (proto.InputEvent, bool) {
	bit := p2 == 0 || p2 == 1
	switch kind {
	case "relative":
		if p1 >= -32767 && p1 <= 32767 && p2 >= -32767 && p2 <= 32767 && (p1 != 0 || p2 != 0) {
			return proto.InputEvent{Type: proto.InMouseRel, P1: int32(p1), P2: int32(p2)}, true
		}
	case "move":
		if p1 >= 0 && p1 <= 65535 && p2 >= 0 && p2 <= 65535 {
			return proto.InputEvent{Type: proto.InMouseAbs, P1: int32(p1), P2: int32(p2)}, true
		}
	case "button":
		if p1 >= 1 && p1 <= 3 && bit {
			return proto.InputEvent{Type: proto.InMouseBtn, P1: int32(p1), P2: int32(p2)}, true
		}
	case "wheel":
		if p2 == 0 && p1 != 0 && p1 >= -12000 && p1 <= 12000 && p1%120 == 0 {
			return proto.InputEvent{Type: proto.InMouseWheel, P1: int32(p1)}, true
		}
	case "key":
		if p1 >= 1 && p1 <= 255 && bit {
			return proto.InputEvent{Type: proto.InKey, P1: int32(p1), P3: int32(p2)}, true
		}
	}
	return proto.InputEvent{}, false
}

func (s *Session) SetInput(epoch int64, enabled bool) bool {
	s.wire.Lock()
	defer s.wire.Unlock()
	s.mu.Lock()
	if !s.aliveLocked() || s.state.Epoch != epoch || enabled && (!s.state.Presented || s.pending != nil) {
		s.mu.Unlock()
		return false
	}
	s.state.InputEnabled = enabled
	s.mu.Unlock()
	if enabled {
		return s.requestGameLayoutLocked()
	}
	return s.releaseHeld() == nil
}

// Public links select a display before capabilities are known. Reply only
// after both a new host's advertisement and local input consent, in either order.
func (s *Session) requestGameLayoutLocked() bool {
	s.mu.Lock()
	request := s.layoutSupported && s.state.InputEnabled && !s.layoutRequested && s.aliveLocked()
	if request {
		s.layoutRequested = true
	}
	s.mu.Unlock()
	return !request || s.write(proto.CtrlClientInfo, proto.Blob([]byte(`{"gameLayoutV1":true}`))) == nil
}

// Synchronous writes give each input a definite outcome; callers should
// coalesce pointer motion and avoid doing network operations on the UI thread.
func (s *Session) Input(epoch int64, kind string, p1, p2 int64) bool {
	e, ok := inputEvent(kind, p1, p2)
	if !ok {
		return false
	}
	s.wire.Lock()
	defer s.wire.Unlock()
	s.mu.Lock()
	ok = s.aliveLocked() && s.state.Epoch == epoch && s.state.Presented && s.state.InputEnabled && s.pending == nil
	if e.Type == proto.InMouseRel {
		ok = ok && s.state.RelativeMouse()
	}
	s.mu.Unlock()
	if !ok {
		return false
	}
	var held *bool
	down := false
	switch e.Type {
	case proto.InMouseBtn:
		held, down = &s.held.buttons[e.P1], e.P2 != 0
	case proto.InKey:
		held, down = &s.held.keys[e.P1], e.P3 != 0
	}
	if held != nil && *held == down {
		return false // duplicate downs and unmatched releases never reach the host
	}
	if s.write(proto.CtrlInputEvent, e.Marshal()) != nil {
		return false
	}
	if held != nil {
		*held = down
	}
	return true
}

type heldInput struct {
	buttons [4]bool
	keys    [256]bool
}

// wire held. All releases share one deadline. Failing a release must fail
// closed rather than switch displays in an uncertain remote input state.
func (s *Session) releaseHeld() error {
	if s.held == (heldInput{}) {
		return nil
	}
	ctx, cancel := context.WithTimeout(s.ctx, writeTimeout)
	defer cancel()
	for i, held := range s.held.buttons {
		if held {
			e := proto.InputEvent{Type: proto.InMouseBtn, P1: int32(i)}
			if err := s.send(ctx, proto.CtrlInputEvent, e.Marshal()); err != nil {
				return err
			}
			s.held.buttons[i] = false
		}
	}
	for i, held := range s.held.keys {
		if held {
			e := proto.InputEvent{Type: proto.InKey, P1: int32(i)}
			if err := s.send(ctx, proto.CtrlInputEvent, e.Marshal()); err != nil {
				return err
			}
			s.held.keys[i] = false
		}
	}
	return nil
}

// RelativeMouse is a scene hint, not a grant. A late hint for a different
// display must not change how coordinates on the current display are read.
func (st State) RelativeMouse() bool {
	return st.Presented && st.InputEnabled && time.Since(st.sceneAt) < 3*time.Second && st.ActiveDisplay >= 0 && st.ActiveDisplay < len(st.Displays) && st.RelativeDisplay == uint32(st.ActiveDisplay+1)
}
