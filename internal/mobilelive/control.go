package mobilelive

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"opengv/internal/desktopcore"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

type displayChange struct {
	request proto.DisplaySwitchRequest
	reply   proto.DisplaySwitchResult
	from    uint16
	started bool
	tail    []desktopcore.AccessUnit
	bytes   int
}

func (c *displayChange) remember(u desktopcore.AccessUnit) {
	if len(u.Data) > maxBytes {
		return
	}
	for len(c.tail) >= maxFrames || c.bytes+len(u.Data) > maxBytes {
		c.bytes -= len(c.tail[0].Data)
		c.tail[0] = desktopcore.AccessUnit{}
		c.tail = c.tail[1:]
	}
	c.tail = append(c.tail, u)
	c.bytes += len(u.Data)
}

// SwitchDisplay invalidates the old surface synchronously. One request is
// allowed at a time. Releases and the request share the same ordered channel.
func (s *Session) SwitchDisplay(epoch int64, index int) bool {
	s.wire.Lock()
	defer s.wire.Unlock()
	s.mu.Lock()
	if !s.aliveLocked() || s.state.Epoch != epoch || !s.state.Presented || !s.state.SwitchSupported ||
		s.pending != nil || index < 0 || index >= len(s.state.Displays) || index == s.state.ActiveDisplay {
		s.mu.Unlock()
		return false
	}
	s.switchID++
	if s.switchID == 0 {
		s.switchID++
	}
	req := proto.DisplaySwitchRequest{ID: s.switchID, Index: uint32(index)}
	s.rotateLocked()
	s.video.gate.Lost() // keep parameters only if the peer later rejects the change
	s.pending = &displayChange{request: req, from: s.video.order.Last() + 1}
	s.deadline = time.Now().Add(switchTimeout)
	s.mu.Unlock()
	return s.releaseHeld() == nil && s.write(proto.CtrlDisplaySwitch, req.Marshal()) == nil
}

func (s *Session) receipt(r proto.DisplaySwitchResult) error {
	s.wire.Lock()
	defer s.wire.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.pending
	if c == nil || !s.aliveLocked() {
		return nil
	}
	ok, err := desktopcore.CheckDisplayReceipt(c.request, c.reply.ID != 0, r, s.state.ActiveDisplay, len(s.state.Displays))
	if !ok || err != nil {
		return err
	}
	c.reply = r
	if r.Status != proto.DisplaySwitchRejected {
		c.from = r.FirstFrame
		s.video.width, s.video.height = int(r.Width), int(r.Height)
		s.video.gate = desktopcore.AVCGate{} // old CSD cannot configure the new display
	}
	s.video.order.BeginAt(c.from)
	s.deadline = time.Now().Add(frameTimeout)
	// Restore ordering across independently scheduled control/video channels.
	// FirstFrame is a uint16 stream boundary, not an ordinary monotonic integer.
	sort.Slice(c.tail, func(i, j int) bool { return c.tail[i].ID-c.from < c.tail[j].ID-c.from })
	for _, u := range c.tail {
		if !desktopcore.FrameAtOrAfter(u.ID, c.from) {
			continue
		}
		if err := s.acceptLocked(u); err != nil {
			return err
		}
	}
	c.tail, c.bytes = nil, 0
	return nil
}

func (s *Session) readControl() error {
	for {
		m, err := s.link.ReadControl(s.ctx)
		if err != nil {
			return err
		}
		switch m.Type {
		case proto.CtrlDisplaySwitched:
			r, err := proto.ParseDisplaySwitchResult(m.Payload)
			if err != nil {
				return err
			}
			if err := s.receipt(r); err != nil {
				return err
			}
		case proto.CtrlPeerInfo:
			// Strip the protocol blob length. Optional peer metadata cannot grant
			// access or identify a user; only consume its advertised capability.
			b := m.Payload
			var peer struct {
				Switch bool `json:"displaySwitchV1"`
			}
			if len(b) >= 4 && len(b) <= 8196 && binary.LittleEndian.Uint32(b) == uint32(len(b)-4) &&
				json.Unmarshal(b[4:], &peer) == nil && peer.Switch {
				s.mu.Lock()
				s.state.SwitchSupported = len(s.state.Displays) > 1
				s.mu.Unlock()
			}
		case proto.CtrlPong:
			s.mu.Lock()
			if s.closePong != nil && len(m.Payload) == 0 {
				select {
				case s.closePong <- struct{}{}:
				default:
				}
			}
			s.mu.Unlock()
			// The typed transport already validates direction and size. M1 does
			// not consume clipboard, quality, privacy, terminal, or port-map data.
		}
	}
}

func (s *Session) watch() error {
	tick := time.NewTicker(keyInterval)
	defer tick.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return s.ctx.Err()
		case <-s.link.Done():
			return nat.ErrDesktopClosed
		case now := <-tick.C:
			if err := s.check(now); err != nil {
				return err
			}
		}
	}
}

func (s *Session) check(now time.Time) error {
	s.wire.Lock()
	defer s.wire.Unlock()
	s.mu.Lock()
	if !s.aliveLocked() {
		s.mu.Unlock()
		return nil
	}
	pendingAck := s.pending != nil && s.pending.reply.ID == 0
	if !s.deadline.IsZero() && !now.Before(s.deadline) {
		s.mu.Unlock()
		if pendingAck {
			return errors.New("等待切屏回执超时")
		}
		return errors.New("等待当前显示屏实际呈现超时")
	}
	request := !pendingAck && s.video.needKey && now.Sub(s.lastKey) >= keyInterval
	if request {
		s.lastKey = now
	}
	s.mu.Unlock()
	if request {
		return s.write(proto.CtrlKeyframe, nil)
	}
	return nil
}
