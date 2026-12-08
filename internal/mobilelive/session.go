// Package mobilelive consumes the already admitted Windows desktop protocol.
// It does not establish trust, control the Android decoder, or inject local input.
package mobilelive

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode"

	"opengv/internal/desktopcore"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

const (
	setupTimeout  = 18 * time.Second
	firstTimeout  = 12 * time.Second
	switchTimeout = 10 * time.Second
	frameTimeout  = 8 * time.Second
	keyInterval   = 500 * time.Millisecond
	writeTimeout  = time.Second
	closePongWait = 350 * time.Millisecond
)

// State distinguishes local presentation from receiving compressed media.
// ActiveDisplay changes only after actual presentation of an acknowledged stream.
type State struct {
	Epoch           int64
	Presented       bool
	InputEnabled    bool
	SwitchSupported bool
	ActiveDisplay   int
	Displays        []string
	// QualitySupported reports that the host accepts a 16-byte CtrlQualitySettings.
	QualitySupported bool
	// PeerMaxFPS and PeerHz bound the requested cadence. Zero means the host did not
	// declare it, so the legacy 144 fps ceiling applies exactly as on the desktop.
	PeerMaxFPS uint32
	PeerHz     uint32
	// Applied* are the values the host reported as running, never what we asked for.
	AppliedKbps  uint32
	AppliedFPS   uint32
	AppliedColor uint32
	// Requested* are the clamped values this session actually wrote, so a request
	// the host never answered is still shown as requested rather than applied.
	RequestedKbps  uint32
	RequestedFPS   uint32
	RequestedColor uint32
	// ReceivedW and ReceivedH are the negotiated capture size, so the UI can gate 4K.
	ReceivedW int
	ReceivedH int
	// QualityPending is true while one profile request awaits its receipt.
	QualityPending bool
}

// Frame owns its Annex-B data. Only IDRs have separate matching SPS and PPS.
type Frame struct {
	Epoch, TimeUs  int64
	Width, Height  int
	Key            bool
	Data, SPS, PPS []byte
}

// wire serializes input/release, epoch changes, and ordered control writes.
// mu is never held across I/O. Decoder access and snapshots use only mu.
type Session struct {
	link    nat.DesktopLink
	ctx     context.Context
	cancel  context.CancelCauseFunc
	end     sync.Once
	endLink sync.Once
	wire    sync.Mutex
	held    heldInput // wire only

	mu       sync.Mutex
	state    State
	running  bool
	closed   bool
	video    videoStream
	switchID uint32
	pending  *displayChange
	// qualityID is monotonic; a receipt settles only the request it echoes.
	qualityID      uint32
	pendingQuality *qualityRequest
	deadline       time.Time // receipt or first real presentation; zero only when settled
	lastKey        time.Time
	closePong      chan struct{} // only used by graceful release; no other outstanding pings
}

// Translate the transport message envelope; handshake ordering and validation
// remain exactly the shared core implementation.
type mediaControl struct{ nat.DesktopLink }

func (m mediaControl) ReadControl(ctx context.Context) (uint32, []byte, error) {
	p, err := m.DesktopLink.ReadControl(ctx)
	return p.Type, p.Payload, err
}

// Open takes an admitted link, negotiates its mandatory control/video/audio
// channels, and owns its teardown. The parent context is the admission lifetime.
func Open(ctx context.Context, link nat.DesktopLink) (*Session, error) {
	if link == nil || ctx == nil {
		return nil, errors.New("缺少已授权的桌面通道")
	}
	setupCtx, cancelSetup := context.WithTimeout(ctx, setupTimeout)
	setup, err := desktopcore.NegotiateMedia(setupCtx, mediaControl{link})
	cancelSetup()
	if err == nil {
		err = context.Cause(ctx)
	}
	if err != nil {
		link.Close()
		return nil, err
	}
	life, cancel := context.WithCancelCause(ctx)
	s := &Session{link: link, ctx: life, cancel: cancel, deadline: time.Now().Add(firstTimeout)}
	s.state = State{Epoch: 1, ActiveDisplay: setup.DisplayIndex, Displays: displayLabels(setup.Displays)}
	s.video = videoStream{width: int(setup.Server.Width), height: int(setup.Server.Height), since: time.Now(), needKey: true}
	s.state.ReceivedW, s.state.ReceivedH = int(setup.Server.Width), int(setup.Server.Height)
	if len(setup.CodecData) != 0 {
		// A config blob may seed parameters, never an issued frame or output receipt.
		s.video.gate.Feed(setup.CodecData)
		s.video.gate.Lost()
	}
	context.AfterFunc(life, s.closeLink) // revocation interrupts a blocked transport, even before Run
	return s, nil
}

func displayLabels(displays []proto.DisplayDesc) []string {
	names := make([]string, len(displays))
	for i, d := range displays {
		name := strings.TrimSpace(strings.Map(func(r rune) rune {
			if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
				return -1
			}
			return r
		}, strings.ToValidUTF8(d.Name, "")))
		names[i] = fmt.Sprintf("显示屏 %d", i+1)
		if name != "" {
			names[i] += "（" + name + "）"
		}
	}
	return names
}

func (s *Session) aliveLocked() bool {
	if s.closed || s.ctx.Err() != nil {
		return false
	}
	select {
	case <-s.link.Done():
		return false
	default:
		return true
	}
}

func (s *Session) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.aliveLocked() {
		return State{ActiveDisplay: -1}
	}
	v := s.state
	v.Displays = append([]string(nil), v.Displays...)
	// Derived from the tracker so no caller can read a stale pending flag.
	v.QualityPending = s.pendingQuality != nil
	return v
}

// Run drains all three mandatory desktop channels until disconnect. Android
// M1 has no audio sink: draining audio is not evidence of sound playback.
func (s *Session) Run(ctx context.Context) error {
	s.mu.Lock()
	if s.running || !s.aliveLocked() {
		s.mu.Unlock()
		return nat.ErrDesktopClosed
	}
	s.running = true
	s.mu.Unlock()
	stop := context.AfterFunc(ctx, func() { s.cancel(context.Cause(ctx)) })
	defer stop()
	workers := [...]func() error{s.readVideo, s.readControl, s.drainAudio, s.watch}
	results := make(chan error, len(workers))
	var wg sync.WaitGroup
	for _, worker := range workers {
		wg.Go(func() { results <- worker() })
	}
	var err error
	select {
	case err = <-results:
	case <-s.ctx.Done():
		err = context.Cause(s.ctx)
	case <-s.link.Done():
		err = nat.ErrDesktopClosed
	}
	if cause := context.Cause(s.ctx); cause != nil {
		err = cause
	}
	s.shutdown(err)
	wg.Wait()
	return err
}

func (s *Session) drainAudio() error {
	for {
		if _, err := s.link.ReadAudioPacket(s.ctx); err != nil {
			return err
		}
	}
}

func (s *Session) closeLink() { s.endLink.Do(s.link.Close) }

// Close invalidates callbacks, then sends held releases before closing if
// admission is still live. A revoked/dead link cannot receive further input;
// the Windows host already releases held input on transport loss.
func (s *Session) Close() { s.shutdown(context.Canceled) }

func (s *Session) shutdown(cause error) {
	s.end.Do(func() {
		s.wire.Lock()
		s.mu.Lock()
		alive := s.aliveLocked()
		var pong chan struct{}
		if alive && s.running && s.held != (heldInput{}) && errors.Is(cause, context.Canceled) {
			pong = make(chan struct{}, 1)
			s.closePong = pong
		}
		s.closed = true
		s.state.Presented, s.state.InputEnabled = false, false
		s.video.discard()
		s.pending = nil
		s.pendingQuality = nil
		s.mu.Unlock()
		if alive {
			if err := s.releaseHeld(); err != nil || pong == nil || s.write(proto.CtrlPing, nil) != nil {
				pong = nil
			}
		}
		s.wire.Unlock()
		if pong != nil {
			// Pion send completion alone does not imply the peer read these releases.
			// Ordered Pong is best effort, never a claim of native OS injection.
			t := time.NewTimer(closePongWait)
			select {
			case <-pong:
			case <-s.ctx.Done():
			case <-s.link.Done():
			case <-t.C:
			}
			t.Stop()
		}
		s.cancel(cause)
		s.closeLink()
	})
}

// A partial input/release/control write is a terminal session error. Never
// accept more input using an uncertain remote held-key or display state.
func (s *Session) write(typ uint32, body []byte) error {
	ctx, stop := context.WithTimeout(s.ctx, writeTimeout)
	defer stop()
	return s.send(ctx, typ, body)
}

func (s *Session) send(ctx context.Context, typ uint32, body []byte) error {
	err := s.link.WriteControl(ctx, typ, body)
	if err != nil {
		s.cancel(err)
	}
	return err
}
