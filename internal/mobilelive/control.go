package mobilelive

import (
	"bytes"
	"errors"
	"sort"
	"time"
	"unicode/utf8"

	"opengv/internal/desktopcore"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

// MaxClipboardBytes matches the desktop client, the host publisher and the
// transport blob limit, so oversized text is refused before it is framed.
const MaxClipboardBytes = 1 << 20

// clipboardQueue keeps at most four remote texts. The oldest is dropped: stale
// clipboard content is worse than none, and a queue is a privacy liability.
const clipboardQueue = 4

// clipboardState is read and written only while Session.mu is held.
type clipboardState struct {
	enabled  bool
	pending  []string
	last     string // last remote text accepted, for echo suppression
	sent     int64
	received int64
	rejected int64
}

// ClipboardStatus reports the opt-in switch, its queue and its counters.
type ClipboardStatus struct {
	Enabled  bool
	Pending  int
	Sent     int64
	Received int64
	Rejected int64
	Limit    int
}

// SetClipboardSync is the only way clipboard handling changes. Off is the
// default and is terminal for queued text: after it nothing is read, stored,
// queued or sent, and no earlier remote text can reach the Android clipboard.
func (s *Session) SetClipboardSync(on bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.aliveLocked() {
		return false
	}
	s.clip.enabled = on
	if !on {
		s.clip.pending, s.clip.last = nil, ""
	}
	return true
}

// ClipboardSync is a locked snapshot for the control centre row.
func (s *Session) ClipboardSync() ClipboardStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.aliveLocked() {
		return ClipboardStatus{Limit: MaxClipboardBytes}
	}
	return ClipboardStatus{
		Enabled: s.clip.enabled, Pending: len(s.clip.pending), Sent: s.clip.sent,
		Received: s.clip.received, Rejected: s.clip.rejected, Limit: MaxClipboardBytes,
	}
}

// NextClipboard pops the oldest remote text. Only an enabled session queues
// text and disabling clears the queue, so a read after the switch is off can
// never write a clipboard the user already closed.
func (s *Session) NextClipboard() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.clip.enabled || !s.aliveLocked() || len(s.clip.pending) == 0 {
		s.clip.pending = nil
		return ""
	}
	text := s.clip.pending[0]
	s.clip.pending = s.clip.pending[1:]
	return text
}

// SendClipboard publishes local text to the peer. Text identical to the last
// accepted remote value is suppressed: applying remote text changes the local
// clipboard, and echoing it back would ping-pong the two machines forever.
func (s *Session) SendClipboard(text string) bool {
	if text == "" || len(text) > MaxClipboardBytes || !utf8.ValidString(text) {
		return false
	}
	s.wire.Lock()
	defer s.wire.Unlock()
	s.mu.Lock()
	allowed := s.aliveLocked() && s.clip.enabled
	echo := allowed && text == s.clip.last
	s.mu.Unlock()
	if !allowed || echo {
		return allowed
	}
	if err := s.write(proto.CtrlClipText, proto.Blob([]byte(text))); err != nil {
		return false
	}
	s.mu.Lock()
	s.clip.sent++
	s.mu.Unlock()
	return true
}

// receiveClipboard stores one remote clipboard text. Clipboard is optional
// traffic, so a malformed or disabled message is counted and dropped instead of
// breaking media that is already flowing.
func (s *Session) receiveClipboard(payload []byte) {
	text, ok := "", false
	if b, err := proto.ReadBlob(bytes.NewReader(payload), MaxClipboardBytes); err == nil && len(b) > 0 && utf8.Valid(b) {
		text, ok = string(b), true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.aliveLocked() || !s.clip.enabled {
		return
	}
	if !ok {
		s.clip.rejected++
		return
	}
	if text == s.clip.last {
		return // an echo of the text this session just sent
	}
	s.clip.last = text
	s.clip.received++
	s.clip.pending = append(s.clip.pending, text)
	if len(s.clip.pending) > clipboardQueue {
		s.clip.pending = s.clip.pending[len(s.clip.pending)-clipboardQueue:]
	}
}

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
			// Optional peer metadata cannot grant access or identify a user; only its
			// advertised capability and running profile are consumed.
			if s.peerInfo(m.Payload) && s.account {
				s.wire.Lock()
				s.requestGameLayoutLocked()
				s.wire.Unlock()
			}
		case proto.CtrlQualityApplied:
			// A malformed optional receipt must not break media that is already flowing.
			if st, err := proto.ParseQualitySettings(m.Payload); err == nil {
				s.qualityApplied(st)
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
		case proto.CtrlClipText:
			s.receiveClipboard(m.Payload)
			// The typed transport already validates direction and size. Clipboard is
			// the only optional control consumed here; quality receipts arrive as
			// CtrlQualityApplied, while privacy, terminal and port-map data stay
			// unconsumed because Android offers no surface for them.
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
	s.qualityExpired(now) // mu is held: the sweep is a field read, never I/O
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
