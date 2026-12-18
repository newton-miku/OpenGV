package nat

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
)

// SwitchLink keeps control on the admitted, ordered link. A negotiated UDP
// path can take over media without restarting the control pump or losing
// queued input. Only a full Swap replaces the admitted link.
type SwitchLink struct {
	mu          sync.RWMutex
	cur         DesktopLink
	controller  bool
	media       DesktopLink // optional, never used for control
	mediaCancel context.CancelFunc

	messages chan DesktopMessage
	video    chan []byte
	audio    chan []byte

	done      chan struct{}
	closeOnce sync.Once

	pumpCtx    context.Context
	pumpCancel context.CancelFunc
	retired    sync.WaitGroup // media cleanup begun before shutdown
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
	s.pumpCtx, s.pumpCancel = ctx, cancel
	go s.pumpControl(ctx, link)
	s.startMedia(ctx, link)
}

func (s *SwitchLink) startMedia(ctx context.Context, link DesktopLink) {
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
		// An ordered burst after a retransmit can briefly fill the queue.
		// Never drop discrete input. Only a sustained stall fails the link.
		if !enqueueDesktopControl(ctx, s.done, s.messages, m) {
			if ctx.Err() == nil {
				s.lost(link)
			}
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
		if ctx.Err() != nil {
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

// A failed optional path retires only itself. ICE readers stay live so the
// receiver can fall back immediately, even if a UDP close frame is lost.
func (s *SwitchLink) lost(link DesktopLink) {
	s.shutdown(link)
}

// Caller holds mu. Register cleanup before publishing the route change.
// Closing a datagram path can wait for an outstanding write.
func (s *SwitchLink) detachMedia() {
	if old := s.media; old != nil {
		s.mediaCancel()
		s.media, s.mediaCancel = nil, nil
		s.retired.Go(old.Close)
	}
}

// Check the failing generation and stop its pumps atomically with respect
// to Swap. Signal shutdown before closing a potentially blocking transport.
// A caller of Close also waits for cleanup when a reader got here first.
func (s *SwitchLink) shutdown(failed DesktopLink) {
	s.mu.Lock()
	link := s.cur
	if failed != nil && failed != link {
		if failed == s.media && s.check() == nil {
			s.detachMedia()
			s.swaps.Add(1)
		}
		s.mu.Unlock()
		return
	}
	if s.check() == nil {
		close(s.done)
		s.pumpCancel()
		s.detachMedia()
	}
	s.mu.Unlock()
	s.closeOnce.Do(func() {
		link.Close()
		s.retired.Wait()
	})
}

func (s *SwitchLink) check() error {
	select {
	case <-s.done:
		return ErrDesktopClosed
	default:
		return nil
	}
}

// SwapMedia installs a media-only path. The original ICE peer remains the
// sole control reader and writer. Both sides watch Done: the sender has no
// media readers to report loss. Ownership of next passes to the switch.
func (s *SwitchLink) SwapMedia(next DesktopLink) error {
	return s.swapMedia(next, nil)
}

func (s *SwitchLink) swapMedia(next DesktopLink, base context.Context) error {
	if next == nil {
		return ErrDesktopClosed
	}
	if next == s {
		return errDesktopMessage
	}
	s.mu.Lock()
	if s.check() != nil || (base != nil && base.Err() != nil) {
		s.mu.Unlock()
		next.Close()
		return ErrDesktopClosed
	}
	if next == s.cur || next == s.media {
		s.mu.Unlock()
		return nil
	}
	select {
	case <-next.Done():
		s.mu.Unlock()
		next.Close()
		return ErrDesktopClosed
	default:
	}
	s.detachMedia()
	ctx, cancel := context.WithCancel(s.pumpCtx)
	s.media, s.mediaCancel = next, cancel
	s.startMedia(ctx, next)
	s.swaps.Add(1)
	s.mu.Unlock()
	go func() {
		select {
		case <-next.Done():
			s.lost(next)
		case <-ctx.Done():
		}
	}()
	return nil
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
	if next == s.media {
		// Never promote a media-only link to the control channel.
		s.mu.Unlock()
		return errDesktopMessage
	}
	s.detachMedia()
	s.pumpCancel()
	s.cur = next
	s.start(next)
	s.swaps.Add(1)
	s.mu.Unlock()
	go old.Close()
	return nil
}

// Swaps counts media route changes, including fallback to ICE.
func (s *SwitchLink) Swaps() uint64 { return s.swaps.Load() }

func (s *SwitchLink) current() DesktopLink {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.check() != nil {
		return nil
	}
	return s.cur
}

func (s *SwitchLink) mediaLink() (DesktopLink, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.check() != nil {
		return nil, false
	}
	if s.media != nil {
		return s.media, true
	}
	return s.cur, false
}

// The host closes the session on a fatal media write error. On UDP loss
// drop this packet and let the next frame re-check the ICE relay rate cap
// before sending. Never retry a partially sent frame on a different route.
func (s *SwitchLink) mediaError(link DesktopLink, optional bool, err error) error {
	if err == nil || !optional || errors.Is(err, ErrDesktopBackpressure) {
		return err
	}
	s.lost(link)
	if s.check() != nil {
		return ErrDesktopClosed
	}
	return ErrDesktopBackpressure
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
	return WriteProfileVideo(s, ctx, id, frame, 0, 0)
}

// WriteVideoAt pins a frame to the generation used for the host's relay
// ceiling check. A later fallback must never redirect that frame onto ICE.
func (s *SwitchLink) WriteVideoAt(ctx context.Context, generation uint64, id uint16, frame []byte, kbps, fps int32) error {
	path, optional := s.mediaLink()
	if path == nil {
		return ErrDesktopClosed
	}
	if s.Swaps() != generation {
		return ErrDesktopBackpressure
	}
	return s.mediaError(path, optional, WriteProfileVideo(path, ctx, id, frame, kbps, fps))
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
	link, optional := s.mediaLink()
	if link == nil {
		return ErrDesktopClosed
	}
	return s.mediaError(link, optional, link.WriteAudioPacket(ctx, b))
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
	for {
		generation := s.Swaps()
		link, optional := s.mediaLink()
		if link == nil {
			return ProbeResult{}, ErrDesktopClosed
		}
		route, err := link.Route()
		if optional {
			select {
			case <-link.Done():
				s.lost(link)
				continue
			default:
			}
		}
		if generation == s.Swaps() {
			if s.check() != nil {
				return ProbeResult{}, ErrDesktopClosed
			}
			return route, err
		}
	}
}

func (s *SwitchLink) LocalCandidates() LocalCandidateSet {
	link, _ := s.mediaLink()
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
		return sw.WriteVideoAt(ctx, sw.Swaps(), id, frame, kbps, fps)
	}
	if link == nil {
		return ErrDesktopClosed
	}
	if direct, ok := link.(interface {
		WritePacedVideo(context.Context, uint16, []byte, int32, int32) error
	}); ok {
		return direct.WritePacedVideo(ctx, id, frame, kbps, fps)
	}
	return link.WriteVideoFrame(ctx, id, frame)
}
