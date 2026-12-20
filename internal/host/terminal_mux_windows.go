package host

import (
	"bytes"
	"context"
	"errors"
	"sync"

	"opengv/internal/proto"
)

// A mux belongs to ONE admitted desktop lifetime. There is no listener,
// durable session, resume token or channel through which a later viewer can
// attach. Only a current, affirmative local decision enables the shells.
type terminalMux struct {
	s                        *session
	ctx                      context.Context
	cancel                   context.CancelFunc
	mu                       sync.Mutex
	workers                  sync.WaitGroup
	last                     uint32
	legacy                   bool
	asking, approved, denied bool
	active                   map[uint32]*hostTerminal
	open                     func(context.Context, int, int) (terminalConsole, error)
}
type hostTerminal struct {
	ctx     context.Context
	cancel  context.CancelFunc
	writes  chan proto.TerminalPacket
	started bool
}

func (s *session) supportsTerminalMux() bool {
	return s.desktop != nil && s.desktop.approveTerminal != nil && s.desktop.ctx != nil &&
		s.h != nil && !s.h.webInvite && !s.limitedAssist && !s.watchOnly
}
func (s *session) terminalGroup(legacy bool) *terminalMux {
	if !s.supportsTerminalMux() || s.videoStopped() {
		return nil
	}
	s.toolMu.Lock()
	defer s.toolMu.Unlock()
	if s.toolsClosed {
		return nil
	}
	if s.mux == nil {
		ctx, cancel := context.WithCancel(s.desktop.ctx)
		s.mux = &terminalMux{s: s, ctx: ctx, cancel: cancel, legacy: legacy, active: map[uint32]*hostTerminal{}, open: openPowerShell}
	}
	if s.mux.legacy != legacy {
		return nil
	}
	return s.mux
}
func (m *terminalMux) stop() {
	m.mu.Lock()
	m.cancel()
	m.mu.Unlock()
	m.workers.Wait()
}
func (m *terminalMux) approve(ctx context.Context) byte {
	s := m.s
	if ctx.Err() != nil || s.videoStopped() {
		return proto.TerminalExited
	}
	// Hold the shared slot through prompt withdrawal and input cleanup.
	// Contention is not a decision on either permission.
	if a := s.apps; a != nil {
		select {
		case a.promptSlot <- struct{}{}:
			defer func() { <-a.promptSlot }()
		default:
			return proto.TerminalBusy
		}
	}
	s.inputMu.Lock()
	if !s.canInjectLocked() {
		s.inputMu.Unlock()
		return proto.TerminalBusy
	}
	s.extraPrompt = true
	s.releaseAll()
	s.inputMu.Unlock()
	defer func() { s.inputMu.Lock(); s.extraPrompt = false; s.inputMu.Unlock() }()
	ask, cancel := context.WithTimeout(ctx, controlConsentTimeout)
	defer cancel()
	allow := s.desktop.approveTerminal(ask)
	// A cancelled tab is not a local refusal. It grants nothing and a
	// new request must still go through the visible permission prompt.
	if ctx.Err() != nil || s.videoStopped() {
		return proto.TerminalExited
	}
	if !allow || ask.Err() != nil {
		return proto.TerminalDenied
	}
	s.inputMu.Lock()
	ok := s.inputAllowedLocked()
	s.inputMu.Unlock()
	if !ok {
		return proto.TerminalDenied
	}
	return proto.TerminalStarted
}
func (s *session) terminalReply(id uint32, op byte, data []byte) error {
	return s.send(proto.CtrlTerminalMux, proto.Blob(proto.TerminalPacket{ID: id, Op: op, Data: data}.Marshal()))
}

// The ingress reader never waits on a prompt, a shell or its stdin. A busy
// terminal cannot starve release events, other windows, or desktop pings.
func (s *session) dispatchTerminal(p proto.TerminalPacket) error {
	m := s.terminalGroup(false)
	if m == nil {
		return s.terminalReply(p.ID, proto.TerminalDenied, nil)
	}
	m.mu.Lock()
	if m.ctx.Err() != nil {
		m.mu.Unlock()
		return nil
	}
	if p.Op != proto.TerminalCreate {
		defer m.mu.Unlock()
		t := m.active[p.ID]
		if t == nil || t.ctx.Err() != nil {
			return nil
		} // late input after natural exit
		if p.Op == proto.TerminalEnd {
			t.cancel()
			return nil
		}
		if !t.started {
			return nil
		} // never queue commands behind a local prompt
		p.Data = bytes.Clone(p.Data) // queued writes outlive the ingress buffer
		select {
		case t.writes <- p:
		default:
			t.cancel() // never execute a later line after losing earlier input
		}
		return nil
	}
	if p.ID <= m.last {
		m.mu.Unlock()
		return errors.New("终端会话编号重复")
	}
	m.last = p.ID
	var refusal byte
	switch {
	case m.denied:
		refusal = proto.TerminalDenied
	case m.asking:
		refusal = proto.TerminalBusy
	case len(m.active) >= proto.MaxTerminals:
		refusal = proto.TerminalLimit
	}
	if refusal != 0 {
		m.mu.Unlock()
		return s.terminalReply(p.ID, refusal, nil)
	}
	ctx, cancel := context.WithCancel(m.ctx)
	t := &hostTerminal{ctx: ctx, cancel: cancel, writes: make(chan proto.TerminalPacket, 32)}
	m.active[p.ID] = t
	needPrompt := !m.approved
	m.asking = needPrompt
	p.Data = bytes.Clone(p.Data)
	m.workers.Go(func() {
		result := m.run(t, p, needPrompt)
		t.cancel()
		m.mu.Lock()
		delete(m.active, p.ID)
		m.mu.Unlock()
		if m.ctx.Err() == nil && !s.videoStopped() {
			_ = s.terminalReply(p.ID, result, nil)
		}
	})
	m.mu.Unlock()
	return nil
}
func (m *terminalMux) run(t *hostTerminal, p proto.TerminalPacket, needPrompt bool) byte {
	if needPrompt {
		result := m.approve(t.ctx)
		m.mu.Lock()
		m.asking = false
		if t.ctx.Err() != nil && result != proto.TerminalDenied {
			result = proto.TerminalExited
		}
		m.approved = result == proto.TerminalStarted
		m.denied = result == proto.TerminalDenied
		m.mu.Unlock()
		if result != proto.TerminalStarted {
			return result
		}
	}
	if t.ctx.Err() != nil || m.s.videoStopped() {
		return proto.TerminalExited
	}
	cols, rows := p.Size()
	c, err := m.open(t.ctx, cols, rows)
	if err != nil {
		if t.ctx.Err() != nil {
			return proto.TerminalExited
		}
		return proto.TerminalUnavailable
	}
	// A blocked read or a full stdin pipe must not be a prerequisite
	// for Close. End, disconnect and writer failure share the same stop.
	closeConsole := sync.OnceFunc(c.Close)
	stopClose := context.AfterFunc(t.ctx, closeConsole)
	defer func() {
		stopClose()
		closeConsole()
	}()
	m.mu.Lock()
	if t.ctx.Err() != nil || m.s.videoStopped() {
		m.mu.Unlock()
		return proto.TerminalExited
	}
	t.started = true
	m.mu.Unlock()
	if err = m.s.terminalReply(p.ID, proto.TerminalStarted, p.Data); err != nil {
		return proto.TerminalExited
	}

	var writer sync.WaitGroup
	writer.Go(func() {
		defer t.cancel()
		for {
			select {
			case <-t.ctx.Done():
				return
			case msg := <-t.writes:
				if t.ctx.Err() != nil || m.s.videoStopped() {
					return
				}
				if msg.Op == proto.TerminalResize {
					if c.Resize(msg.Size()) != nil || m.s.terminalReply(p.ID, proto.TerminalResized, msg.Data) != nil {
						return
					}
				} else {
					n, err := c.Write(msg.Data)
					if err != nil || n != len(msg.Data) {
						return
					}
				}
			}
		}
	})
	buf := make([]byte, proto.MaxTerminalPacket-proto.TerminalHeader)
	for {
		n, err := c.Read(buf)
		if t.ctx.Err() != nil || m.s.videoStopped() {
			break
		}
		if n > 0 && m.s.terminalReply(p.ID, proto.TerminalData, buf[:n]) != nil {
			break
		}
		if err != nil {
			break
		}
	}
	t.cancel()
	closeConsole()
	writer.Wait()
	return proto.TerminalExited
}

// Older Windows clients expect plain cmd output, not VT escape sequences.
// Keep their wire protocol, but never let a legacy message bypass consent.
func (s *session) legacyDesktopTerminal(typ uint32, b []byte) error {
	m := s.terminalGroup(true)
	if m == nil {
		return s.send(proto.CtrlTerminalClose, proto.Blob(nil))
	}
	m.mu.Lock()
	if m.ctx.Err() != nil {
		m.mu.Unlock()
		return nil
	}
	if typ == proto.CtrlTerminalOpen {
		if len(b) != 8 || m.denied {
			m.mu.Unlock()
			return s.send(proto.CtrlTerminalClose, proto.Blob(nil))
		}
		if !m.approved {
			if m.asking && m.active[0].ctx.Err() == nil {
				// Repeated Open for the same unnumbered slot. Do not
				// send a Close that would invalidate its pending prompt.
				m.mu.Unlock()
				return nil
			}
			ask, cancel := context.WithCancel(m.ctx)
			t := &hostTerminal{ctx: ask, cancel: cancel}
			m.active[0] = t
			if !m.asking {
				m.asking = true
				m.workers.Go(func() { m.legacyPrompt(t) })
			}
			m.mu.Unlock()
			return nil
		}
	}
	if typ == proto.CtrlTerminalClose && m.asking {
		m.active[0].cancel()
	}
	allowed := m.approved
	m.mu.Unlock()
	if !allowed {
		return nil
	}
	switch typ {
	case proto.CtrlTerminalOpen:
		if err := s.openTerminal(); err != nil {
			return s.send(proto.CtrlTerminalClose, proto.Blob(nil))
		}
	case proto.CtrlTerminalClose:
		s.closeTerminal()
	case proto.CtrlTerminalInput:
		if len(b) > 0 && len(b) <= toolInputLimit {
			_ = s.terminalInput(b)
		}
	}
	return nil
}

// Close followed by Open may reach us before the cancelled prompt has
// disappeared. Serialize the dialogs, and never apply an old answer (or
// send an unnumbered Close) to its replacement.
func (m *terminalMux) legacyPrompt(t *hostTerminal) {
	for {
		answer := m.approve(t.ctx)
		m.mu.Lock()
		next := m.active[0]
		current := t.ctx.Err() == nil && !m.s.videoStopped()
		t.cancel()
		if next != t {
			m.mu.Unlock()
			t = next
			continue
		}
		delete(m.active, 0)
		m.asking = false
		m.denied = answer == proto.TerminalDenied
		m.approved = answer == proto.TerminalStarted && current
		ok := m.approved && m.s.openTerminal() == nil
		m.mu.Unlock()
		if current && !ok && m.ctx.Err() == nil {
			_ = m.s.send(proto.CtrlTerminalClose, proto.Blob(nil))
		}
		return
	}
}
