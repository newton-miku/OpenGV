package nat

import (
	"context"
	"sync"
	"sync/atomic"
)

// SwitchLink presents one DesktopLink while the session may still replace the
// transport underneath it. The desktop session is built on ICE before a punch
// is known to work, so a successful punch swaps the ICE peer for the punched
// one without restarting capture, encoder or controller state.
//
// Readers never touch the replaced link: every transport gets its own pump
// goroutine that forwards into the switch's channels, and a pump that loses its
// link exits silently instead of reporting the swap as a failure.
type SwitchLink struct {
	mu         sync.RWMutex
	cur        DesktopLink
	controller bool

	messages chan DesktopMessage
	video    chan []byte
	audio    chan []byte

	done      chan struct{}
	closeOnce sync.Once

	pumpCancel context.CancelFunc
	swaps      atomic.Uint64
}

// NewSwitchLink starts pumping the initial transport.
func NewSwitchLink(link DesktopLink, controller bool) *SwitchLink {
	s := &SwitchLink{
		cur: link, controller: controller,
		messages: make(chan DesktopMessage, directLinkQueue),
		video:    make(chan []byte, directLinkQueue),
		audio:    make(chan []byte, directLinkQueue),
		done:     make(chan struct{}),
	}
	s.mu.Lock()
	s.start(link)
	s.mu.Unlock()
	return s
}

// start launches the pumps for one transport. The caller holds mu.
func (s *SwitchLink) start(link DesktopLink) {
	ctx, cancel := context.WithCancel(context.Background())
	s.pumpCancel = cancel
	go s.pumpControl(ctx, link)
	if s.controller {
		go s.pumpMedia(ctx, link, link.ReadVideoFragment, s.video)
		go s.pumpMedia(ctx, link, link.ReadAudioPacket, s.audio)
	}
}

func (s *SwitchLink) pumpControl(ctx context.Context, link DesktopLink) {
	for {
		m, err := link.ReadControl(ctx)
		if err != nil {
			if ctx.Err() == nil {
				s.lost(link)
			}
			return
		}
		select {
		case s.messages <- m:
		case <-ctx.Done():
			return
		case <-s.done:
			return
		default:
			// A dropped discrete input would leave a remote button held.
			s.lost(link)
			return
		}
	}
}

func (s *SwitchLink) pumpMedia(ctx context.Context, link DesktopLink, read func(context.Context) ([]byte, error), out chan []byte) {
	for {
		b, err := read(ctx)
		if err != nil {
			if ctx.Err() == nil {
				s.lost(link)
			}
			return
		}
		select {
		case out <- b:
		case <-ctx.Done():
			return
		case <-s.done:
			return
		default:
			// Media is droppable; losing one frame is better than stalling.
		}
	}
}

// lost closes the link only when the failing transport is still the current one.
func (s *SwitchLink) lost(link DesktopLink) {
	s.shutdown(link)
}

// Check the failing generation and stop its pumps atomically with respect
// to Swap. Signal shutdown before closing a potentially blocking transport.
// A caller of Close also waits for cleanup when a reader got here first.
func (s *SwitchLink) shutdown(failed DesktopLink) {
	s.mu.Lock()
	link := s.cur
	if failed != nil && failed != link {
		s.mu.Unlock()
		return
	}
	if s.check() == nil {
		close(s.done)
		s.pumpCancel()
	}
	s.mu.Unlock()
	s.closeOnce.Do(link.Close)
}

func (s *SwitchLink) check() error {
	select {
	case <-s.done:
		return ErrDesktopClosed
	default:
		return nil
	}
}

// Swap installs next as the transport and retires the previous one. It is safe
// to call from any goroutine; the previous link is closed asynchronously so a
// blocking Close cannot stall the caller.
func (s *SwitchLink) Swap(next DesktopLink) error {
	if next == nil {
		return ErrDesktopClosed
	}
	s.mu.Lock()
	if err := s.check(); err != nil {
		s.mu.Unlock()
		next.Close()
		return err
	}
	old := s.cur
	if old == next {
		s.mu.Unlock()
		return nil
	}
	s.pumpCancel()
	s.cur = next
	s.start(next)
	s.swaps.Add(1)
	s.mu.Unlock()
	go old.Close()
	return nil
}

// Swaps reports how many times the transport was replaced; the acceptance
// report uses it to prove the session really moved onto the punched path.
func (s *SwitchLink) Swaps() uint64 { return s.swaps.Load() }

func (s *SwitchLink) current() DesktopLink {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.check() != nil {
		return nil
	}
	return s.cur
}

func (s *SwitchLink) WriteControl(ctx context.Context, typ uint32, body []byte) error {
	link := s.current()
	if link == nil {
		return ErrDesktopClosed
	}
	return link.WriteControl(ctx, typ, body)
}

func (s *SwitchLink) ReadControl(ctx context.Context) (DesktopMessage, error) {
	if err := s.check(); err != nil {
		return DesktopMessage{}, err
	}
	select {
	case m := <-s.messages:
		return m, s.check()
	case <-ctx.Done():
		return DesktopMessage{}, ctx.Err()
	case <-s.done:
		return DesktopMessage{}, ErrDesktopClosed
	}
}

func (s *SwitchLink) WriteVideoFrame(ctx context.Context, id uint16, frame []byte) error {
	link := s.current()
	if link == nil {
		return ErrDesktopClosed
	}
	return link.WriteVideoFrame(ctx, id, frame)
}

func (s *SwitchLink) ReadVideoFragment(ctx context.Context) ([]byte, error) {
	if err := s.check(); err != nil {
		return nil, err
	}
	select {
	case b := <-s.video:
		return b, s.check()
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.done:
		return nil, ErrDesktopClosed
	}
}

func (s *SwitchLink) WriteAudioPacket(ctx context.Context, b []byte) error {
	link := s.current()
	if link == nil {
		return ErrDesktopClosed
	}
	return link.WriteAudioPacket(ctx, b)
}

func (s *SwitchLink) ReadAudioPacket(ctx context.Context) ([]byte, error) {
	if err := s.check(); err != nil {
		return nil, err
	}
	select {
	case b := <-s.audio:
		return b, s.check()
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.done:
		return nil, ErrDesktopClosed
	}
}

func (s *SwitchLink) Route() (ProbeResult, error) {
	link := s.current()
	if link == nil {
		return ProbeResult{}, ErrDesktopClosed
	}
	return link.Route()
}

func (s *SwitchLink) LocalCandidates() LocalCandidateSet {
	link := s.current()
	if link == nil {
		return LocalCandidateSet{}
	}
	return link.LocalCandidates()
}

func (s *SwitchLink) DirectOnly() bool {
	link := s.current()
	return link != nil && link.DirectOnly()
}

func (s *SwitchLink) Done() <-chan struct{} { return s.done }

func (s *SwitchLink) Close() {
	s.shutdown(nil)
}

var _ DesktopLink = (*SwitchLink)(nil)

// WriteProfileVideo leaves ICE congestion control to its own transport.
func WriteProfileVideo(link DesktopLink, ctx context.Context, id uint16, frame []byte, kbps, fps int32) error {
	if sw, ok := link.(*SwitchLink); ok {
		link = sw.current()
	}
	if link == nil {
		return ErrDesktopClosed
	}
	if direct, ok := link.(*DirectPeer); ok {
		return direct.WritePacedVideo(ctx, id, frame, kbps, fps)
	}
	return link.WriteVideoFrame(ctx, id, frame)
}
