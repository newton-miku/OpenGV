// Package mobilelive consumes the already admitted Windows desktop protocol.
// It does not establish trust, control the Android decoder, or inject local input.
package mobilelive

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode"

	"opengv/internal/codec"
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
	TextInputV1     bool
	GameTag         string
	sceneAt         time.Time
	RelativeDisplay uint32 // One-based smart mouse hint; zero means absolute.
	Displays        []string
	// QualitySupported reports that the host accepts a 16-byte CtrlQualitySettings.
	QualitySupported bool
	// PeerMaxFPS and PeerHz bound the requested cadence. Zero means the host did not
	// declare it, so the legacy 144 fps ceiling applies exactly as on the desktop.
	PeerMaxFPS                uint32
	PeerHz                    uint32
	VideoRatesV1              bool
	CaptureFPS10, EncodeFPS10 uint32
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

// AudioStatus is a snapshot of the local playback path. Ready is derived from
// decoded packets alone: a host without a capture device sends nothing, and the
// UI must show that instead of claiming sound is on.
type AudioStatus struct {
	Enabled  bool
	Ready    bool
	Muted    bool
	Rate     int
	Channels int
	// Blocks counts decoded 10 ms blocks; Dropped counts blocks never played,
	// either because playback was muted or because the latency budget was full.
	Blocks  int64
	Dropped int64
	Queued  int
}

const (
	// The desktop protocol always sends 48 kHz interleaved stereo IMA ADPCM, so
	// Android playback needs no negotiation: the same decoder the Windows client
	// runs produces the same PCM.
	AudioSampleRate = int(proto.AudioRate)
	AudioChannels   = int(proto.AudioChannels)
	// audioQueueBlocks bounds jitter buffering to 80 ms. Past that a sample is
	// useless for remote control, so whole blocks are dropped rather than queued.
	audioQueueBlocks = 8
	audioScratchSize = codec.BlockSamples * AudioChannels
)

// audioState is read and written only while Session.mu is held.
type audioState struct {
	decoder *codec.Decoder
	scratch []int16
	seq     uint16
	seen    bool
	enabled bool // local playback opt-in; decoding and counting continue while off
	blocks  int64
	dropped int64
	queue   [][]byte
	muted   bool
}

// wire serializes input/release, epoch changes, and ordered control writes.
// mu is never held across I/O. Decoder access and snapshots use only mu.
type Session struct {
	account, layoutSupported, layoutRequested bool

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
	ratesAt        time.Time
	deadline       time.Time // receipt or first real presentation; zero only when settled
	lastKey        time.Time
	closePong      chan struct{} // only used by graceful release; no other outstanding pings
	// audio is the local playback sink; clip is the opt-in clipboard bridge.
	audio audioState
	clip  clipboardState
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
	return openMediaSession(ctx, link, setup, true)
}

// OpenWith starts a session on a link whose handshake has already finished. A
// LAN link negotiates on its own stream and publishes real media ports, which
// NegotiateMedia rejects by design, so the mobile client hands the equivalent
// MediaSetup here instead of replaying the public-Internet negotiation.
func OpenWith(ctx context.Context, link nat.DesktopLink, setup desktopcore.MediaSetup) (*Session, error) {
	return openMediaSession(ctx, link, setup, false)
}

func openMediaSession(ctx context.Context, link nat.DesktopLink, setup desktopcore.MediaSetup, account bool) (*Session, error) {
	if link == nil || ctx == nil {
		return nil, errors.New("缺少已授权的桌面通道")
	}
	if setup.DisplayIndex < 0 || setup.DisplayIndex >= len(setup.Displays) {
		link.Close()
		return nil, errors.New("协商结果缺少可用的显示屏")
	}
	if cause := context.Cause(ctx); cause != nil {
		link.Close()
		return nil, cause
	}
	life, cancel := context.WithCancelCause(ctx)
	s := &Session{account: account, link: link, ctx: life, cancel: cancel, deadline: time.Now().Add(firstTimeout)}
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
	if !v.RelativeMouse() {
		v.GameTag = ""
	}
	// Reports normally arrive every second. Do not substitute negotiated FPS
	// for missing measurements, or keep old samples across a display switch.
	if !v.Presented || s.pending != nil || time.Since(s.ratesAt) >= 3*time.Second {
		v.VideoRatesV1, v.CaptureFPS10, v.EncodeFPS10 = false, 0, 0
	}
	v.Displays = append([]string(nil), v.Displays...)
	// Derived from the tracker so no caller can read a stale pending flag.
	v.QualityPending = s.pendingQuality != nil
	return v
}

// Run owns all three mandatory desktop channels until disconnect. Audio is
// decoded into a bounded playback queue; nothing is claimed as audible until a
// real block arrives.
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
	workers := [...]func() error{s.readVideo, s.readControl, s.readAudio, s.watch}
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

// readAudio is the mandatory audio channel's only reader. Every packet reaches
// the decoder before any filtering, so muting never desyncs the block sequence
// from what the host actually sent.
func (s *Session) readAudio() error {
	for {
		pkt, err := s.link.ReadAudioPacket(s.ctx)
		if err != nil {
			return err
		}
		s.acceptAudio(pkt)
	}
}

// acceptAudio decodes one wire packet into the playback queue. The transport
// already filters direction and size; the header check here keeps a hand-made
// packet from reaching the decoder under a false block length.
func (s *Session) acceptAudio(pkt []byte) {
	if len(pkt) != 6+codec.PacketSize || binary.LittleEndian.Uint16(pkt) != proto.AudioMagic ||
		int(binary.LittleEndian.Uint16(pkt[4:])) != codec.PacketSize {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.aliveLocked() {
		return
	}
	a := &s.audio
	seq := binary.LittleEndian.Uint16(pkt[2:])
	if a.seen && int16(seq-a.seq) <= 0 {
		return // duplicate or late block: audio playback never rewinds
	}
	if a.decoder == nil {
		a.decoder = codec.NewDecoder()
	}
	if a.scratch == nil {
		a.scratch = make([]int16, audioScratchSize)
	}
	n := a.decoder.DecodePacket(pkt[6:], a.scratch)
	if n <= 0 {
		return
	}
	a.seq, a.seen = seq, true
	a.blocks++
	if !a.enabled || a.muted {
		a.dropped++
		return
	}
	if len(a.queue) == audioQueueBlocks {
		// Drop the oldest block: a backlog older than the 80 ms budget is already
		// stale for remote control, and keeping the newest keeps playback aligned
		// with the picture the user is watching.
		a.queue[0] = nil
		a.queue = a.queue[1:]
		a.dropped++
	}
	block := make([]byte, n*2) // 16-bit little-endian samples, as AudioTrack expects
	for i := range n {
		binary.LittleEndian.PutUint16(block[i*2:], uint16(a.scratch[i]))
	}
	a.queue = append(a.queue, block)
}

// Audio reports what the playback path really has, never what was negotiated.
func (s *Session) Audio() AudioStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.aliveLocked() {
		return AudioStatus{Rate: AudioSampleRate, Channels: AudioChannels}
	}
	return AudioStatus{
		Enabled: s.audio.enabled, Ready: s.audio.blocks > 0, Muted: s.audio.muted, Rate: AudioSampleRate,
		Channels: AudioChannels, Blocks: s.audio.blocks, Dropped: s.audio.dropped, Queued: len(s.audio.queue),
	}
}

// SetAudioEnabled is the local playback opt-in. Off is the default: the Android
// sink is only created after the user turns sound on, while decoding and block
// counting continue so "no audio track" stays distinguishable from "muted".
// Turning it off discards queued samples.
func (s *Session) SetAudioEnabled(on bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.aliveLocked() {
		return false
	}
	s.audio.enabled = on
	if !on {
		s.audio.queue = nil
	}
	return true
}

// SetAudioMuted silences local playback. Decoding continues so block counts and
// sequencing keep matching the wire; only the samples are dropped.
func (s *Session) SetAudioMuted(muted bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.aliveLocked() {
		return false
	}
	s.audio.muted = muted
	if muted {
		s.audio.queue = nil // never replay a pre-mute backlog after unmuting
	}
	return true
}

// NextAudio hands one decoded 10 ms block to the AudioTrack writer as 960
// interleaved 16-bit little-endian stereo samples (48 kHz). The caller owns the
// returned copy; nil means playback is off or no block arrived, and polling is
// the caller's cadence, not an error.
func (s *Session) NextAudio() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.aliveLocked() || !s.audio.enabled || len(s.audio.queue) == 0 {
		s.audio.queue = nil
		return nil
	}
	block := s.audio.queue[0]
	s.audio.queue[0] = nil
	s.audio.queue = s.audio.queue[1:]
	return block
}

func (s *Session) closeLink() { s.endLink.Do(s.link.Close) }

// Close invalidates callbacks, then sends held releases before closing if
// admission is still live. A revoked/dead link cannot receive further input;
// the Windows host already releases held input on transport loss.
func (s *Session) Close() { s.shutdown(context.Canceled) }

func (s *Session) shutdown(cause error) {
	s.end.Do(func() {
		// An earlier input write may still own wire. Invalidate clipboard
		// work before waiting behind any senders already queued there.
		s.RestrictClipboard()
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
		s.audio.queue = nil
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
