package mobilelive

import (
	"bytes"
	"encoding/binary"
	"errors"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"opengv/internal/desktopcore"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

// MaxClipboardBytes is the legacy LAN TCP limit, in UTF-8 bytes. Account
// sessions must also fit an ICE control message, even on a direct route.
const MaxClipboardBytes = 1 << 20

const clipboardQueue = 4

// All fields are protected by Session.mu. A restriction is permanent for
// this session; an ordinary peer report can never undo it or opt the user in.
type clipboardState struct {
	reported   bool
	restricted bool
	enabled    bool
	revision   int64 // local grant generation, including off -> on and epoch changes
	pending    []string
	last       string // last text handed to the local consumer, not the queue tail
	sent       int64
	received   int64
	rejected   int64
}

// ClipboardStatus separates current eligibility from the session's opt-in.
type ClipboardStatus struct {
	Available bool  `json:"available"`
	Enabled   bool  `json:"enabled"`
	Epoch     int64 `json:"epoch"`
	Grant     int64 `json:"grant"`
	Pending   int   `json:"pending"`
	Sent      int64 `json:"sent"`
	Received  int64 `json:"received"`
	Rejected  int64 `json:"rejected"`
	Limit     int   `json:"limit"`
}

func (s *Session) clipboardLimit() int {
	if s.account {
		return proto.DesktopClipboardBytes
	}
	return MaxClipboardBytes
}

func (c *clipboardState) discard() {
	c.revision++
	c.pending, c.last = nil, ""
}

func (c *clipboardState) restrict() {
	c.restricted, c.enabled = true, false
	c.discard()
}

// RestrictClipboard permanently blocks the session at watch-only admission
// or teardown. It only touches local state and never waits for wire.
func (s *Session) RestrictClipboard() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clip.restrict()
}

// A presented frame is not a scope report. LAN must have both. Account
// control already has its grant; neither route needs a mouse/keyboard opt-in.
func (s *Session) clipboardReadyLocked() bool {
	return !s.clip.restricted && (s.account || s.clip.reported) &&
		s.state.Epoch > 0 && s.state.Presented && s.pending == nil
}

func (s *Session) clipboardActiveLocked() bool {
	return s.clip.enabled && s.clipboardReadyLocked() && s.aliveLocked()
}

// SetClipboardSync changes the user's opt-in for the current presentation.
func (s *Session) SetClipboardSync(on bool) bool {
	return s.SetClipboardSyncAt(s.State().Epoch, on)
}

// SetClipboardSyncAt checks the caller's presentation and changes consent
// under the same lock. The UI can revoke even while a sender waits for wire.
// Keep this path state-only: no wire lock, callbacks or transport writes.
func (s *Session) SetClipboardSyncAt(epoch int64, on bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.aliveLocked() || on && (epoch != s.state.Epoch || !s.clipboardReadyLocked()) {
		return false
	}
	if on && !s.clip.enabled {
		s.clip.revision++
	} else if !on {
		s.clip.discard()
	}
	s.clip.enabled = on
	return true
}

// ClipboardSync is a locked snapshot for the control centre row.
func (s *Session) ClipboardSync() ClipboardStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.aliveLocked() {
		return ClipboardStatus{Limit: s.clipboardLimit()}
	}
	ready := s.clipboardReadyLocked()
	var grant int64
	if ready && s.clip.enabled {
		grant = s.clip.revision
	}
	return ClipboardStatus{
		Available: ready, Enabled: s.clip.enabled, Epoch: s.state.Epoch, Grant: grant, Pending: len(s.clip.pending),
		Sent: s.clip.sent, Received: s.clip.received, Rejected: s.clip.rejected, Limit: s.clipboardLimit(),
	}
}

// NextClipboard pops the oldest remote text for the current presentation.
func (s *Session) NextClipboard() string {
	return s.nextClipboard(0, 0)
}

// NextClipboardForGrant never consumes a later grant's queue. Zero is reserved
// for the legacy unscoped entry point above, not a valid Android grant.
func (s *Session) NextClipboardForGrant(epoch, grant int64) string {
	if epoch <= 0 || grant <= 0 {
		return ""
	}
	return s.nextClipboard(epoch, grant)
}

func (s *Session) nextClipboard(epoch, grant int64) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if grant != 0 && (epoch != s.state.Epoch || grant != s.clip.revision) {
		return ""
	}
	if !s.clipboardActiveLocked() || len(s.clip.pending) == 0 {
		return ""
	}
	s.clip.last = s.clip.pending[0]
	s.clip.pending[0] = ""
	s.clip.pending = s.clip.pending[1:]
	return s.clip.last
}

// SendClipboard publishes local text for the current presentation.
func (s *Session) SendClipboard(text string) bool {
	return s.SendClipboardAt(s.State().Epoch, text)
}

// SendClipboardAt rechecks consent and presentation after any earlier control
// writes. Oversized or stale text is a local refusal, not a transport failure.
func (s *Session) SendClipboardAt(epoch int64, text string) bool {
	return s.sendClipboardAt(epoch, 0, text)
}

// SendClipboardForGrant also fences a caller preempted before it reached Go.
func (s *Session) SendClipboardForGrant(epoch, grant int64, text string) bool {
	return grant > 0 && s.sendClipboardAt(epoch, grant, text)
}

func (s *Session) sendClipboardAt(epoch, grant int64, text string) bool {
	if text == "" || len(text) > s.clipboardLimit() {
		return false
	}
	s.mu.Lock()
	revision := s.clip.revision
	allowed := (grant == 0 || grant == revision) && epoch == s.state.Epoch && s.clipboardActiveLocked()
	s.mu.Unlock()
	if !allowed || strings.IndexByte(text, 0) >= 0 || !utf8.ValidString(text) {
		return false
	}
	body := proto.Blob([]byte(text))
	s.wire.Lock()
	defer s.wire.Unlock()
	s.mu.Lock()
	allowed = revision == s.clip.revision && epoch == s.state.Epoch && s.clipboardActiveLocked()
	echo := text == s.clip.last
	if allowed && !echo {
		s.clip.last = "" // a different local copy ends echo suppression
	}
	s.mu.Unlock()
	if !allowed || echo {
		return allowed
	}
	if err := s.write(proto.CtrlClipText, body); err != nil {
		return false
	}
	s.mu.Lock()
	s.clip.sent++
	s.mu.Unlock()
	return true
}

// The transport delivers a complete length-prefixed blob. Do not allocate a
// string while disabled, or publish work validated across a consent change.
func (s *Session) receiveClipboard(payload []byte) {
	s.mu.Lock()
	if !s.clipboardActiveLocked() {
		s.mu.Unlock()
		return
	}
	revision := s.clip.revision
	s.mu.Unlock()

	text := ""
	if n := len(payload) - 4; n > 0 && n <= s.clipboardLimit() &&
		binary.LittleEndian.Uint32(payload) == uint32(n) &&
		bytes.IndexByte(payload[4:], 0) < 0 && utf8.Valid(payload[4:]) {
		text = string(payload[4:])
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if revision != s.clip.revision || !s.clipboardActiveLocked() {
		return
	}
	if text == "" {
		s.clip.rejected++
		return
	}
	q := s.clip.pending
	if len(q) == 0 && text == s.clip.last || len(q) > 0 && text == q[len(q)-1] {
		return
	}
	s.clip.received++
	if len(q) == clipboardQueue {
		q[0] = ""
		q = q[1:]
	}
	s.clip.pending = append(q, text)
}

type displayChange struct {
	request proto.DisplaySwitchRequest
	reply   proto.DisplaySwitchResult
	from    uint16
	started bool
	lastIDR uint16 // valid when started, including a key accepted during replay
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
		if _, err := s.acceptLocked(u); err != nil {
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
			// Reports can narrow the admitted scope, never grant user consent.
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
