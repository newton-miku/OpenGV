package mobilelive

import (
	"bytes"
	"fmt"
	"time"

	"opengv/internal/desktopcore"
	"opengv/internal/proto"
)

const (
	maxFrames   = 8
	maxBytes    = 8 << 20
	maxReceipts = 64
)

type videoStream struct {
	order         desktopcore.Order
	gate          desktopcore.AVCGate
	width, height int // authorized handshake/receipt dimensions
	sps, pps      []byte
	needKey       bool
	since         time.Time
	lastPTS       int64

	queue     []*Frame
	bytes     int
	offered   int64   // at most one AU issued but not yet submitted
	submitted []int64 // sorted, bounded; no compressed data retained
}

func (f *Frame) bytes() int { return len(f.Data) + len(f.SPS) + len(f.PPS) }

func (v *videoStream) discard() {
	clear(v.queue)
	v.queue, v.submitted = nil, nil
	v.sps, v.pps = nil, nil
	v.bytes, v.offered = 0, 0
}

// Called under wire and mu. Pending release is flushed under wire after mu
// unlocks. Never use the previous surface as evidence in a new generation.
func (s *Session) rotateLocked() {
	s.state.Epoch++
	s.state.RelativeDisplay, s.state.GameTag = 0, ""
	s.ratesAt = time.Time{}
	s.state.Presented, s.state.InputEnabled = false, false
	// Preserve this session's opt-in, but never carry old text or delayed
	// sends across a display change or decoder reset.
	s.clip.discard()
	s.video.discard()
	s.video.needKey = true
	if s.deadline.IsZero() {
		s.deadline = time.Now().Add(frameTimeout)
	}
}

func (s *Session) lostLocked() {
	if !s.video.needKey {
		s.rotateLocked()
	}
	s.video.gate.Lost()
	s.video.order.Lost()
}

func (s *Session) readVideo() error {
	var assembler desktopcore.Assembler // owned only by this reader
	// Keep the change itself: Rendered may clear s.pending before the next read.
	var staged *displayChange
	for {
		packet, err := s.link.ReadVideoFragment(s.ctx)
		if err != nil {
			return err
		}
		if staged != nil {
			if s.stageFragment(staged, &assembler, packet) {
				continue
			}
			staged = nil
		}
		u, evicted, valid := assembler.Push(packet)
		if u.Data == nil && valid && evicted == 0 {
			continue
		}
		var acceptedKey bool
		staged, acceptedKey, err = s.ingestUnit(u, !valid || evicted != 0)
		if err != nil {
			return err
		}
		if acceptedKey {
			assembler.DiscardBefore(u.ID)
		}
	}
}

// Only after staging an AU can a receipt independently accept an IDR. Either
// stage this packet before replay (loss is ignored while awaiting the reply),
// or retire the replayed key's predecessors before Push can evict them.
func (s *Session) stageFragment(c *displayChange, a *desktopcore.Assembler, packet []byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.reply.ID != 0 {
		if c.started {
			a.DiscardBefore(c.lastIDR)
		}
		return false
	}
	if s.pending == c && s.aliveLocked() {
		if u, _, _ := a.Push(packet); u.Data != nil {
			c.remember(u)
		}
	}
	return true
}

func (s *Session) ingestUnit(u desktopcore.AccessUnit, loss bool) (staged *displayChange, acceptedKey bool, err error) {
	s.wire.Lock()
	defer s.wire.Unlock()
	s.mu.Lock()
	if !s.aliveLocked() {
		s.mu.Unlock()
		return nil, false, nil // closing: allow the control reader to drain through Pong
	}
	if c := s.pending; c != nil && c.reply.ID == 0 {
		if u.Data != nil {
			c.remember(u) // UDP/unordered media may beat the ordered switch receipt
			staged = c
		}
		s.mu.Unlock()
		return staged, false, nil
	}
	if loss {
		s.lostLocked()
	}
	if u.Data != nil {
		acceptedKey, err = s.acceptLocked(u)
	}
	quiet := !s.state.InputEnabled
	s.mu.Unlock()
	if err == nil && quiet {
		err = s.releaseHeld()
	}
	return nil, acceptedKey, err
}

// A current, non-VCL AU may announce CSD before the IDR. Unlike a P-frame,
// these parameters may be needed to parse the new stream. AVCGate validates
// the complete AU before it can start decoding.
func dependentVCL(b []byte) bool {
	for i := 0; i+3 < len(b); i++ {
		if b[i] == 0 && b[i+1] == 0 && b[i+2] == 1 {
			if n := b[i+3] & 31; n >= 1 && n <= 4 {
				return true
			}
		}
	}
	return false
}

// acceptedKey is true only after a validated IDR has entered the codec queue.
func (s *Session) acceptLocked(u desktopcore.AccessUnit) (acceptedKey bool, err error) {
	v := &s.video
	key := proto.HasAnnexBIDR(u.Data)
	if c := s.pending; c != nil && !c.started {
		if !desktopcore.FrameAtOrAfter(u.ID, c.from) {
			return false, nil // do not let pre-boundary CSD configure the new decoder
		}
		if !key && dependentVCL(u.Data) {
			return false, nil // a dependent AU can complete before the eligible IDR
		}
	}
	decode, gap := v.order.Accept(u.ID, key)
	if !decode && !gap {
		return false, nil // late or duplicate; do not rewind the parameter-set cache
	}
	if gap {
		s.lostLocked()
	}
	// A current non-VCL AU can carry parameter sets even while awaiting IDR.
	f, need := v.gate.Feed(u.Data)
	if need {
		s.lostLocked() // malformed/skipped reference breaks the decode chain
	}
	if !decode || f == nil {
		return false, nil
	}
	if f.Width != v.width || f.Height != v.height {
		return false, fmt.Errorf("视频配置尺寸 %d × %d 与协商结果 %d × %d 不一致", f.Width, f.Height, v.width, v.height)
	}
	packed := &Frame{Width: f.Width, Height: f.Height, Key: f.Key, Data: f.Data, SPS: f.SPS, PPS: f.PPS}
	pressure := len(v.queue) >= maxFrames || v.bytes+packed.bytes() > maxBytes
	change := f.Key && v.sps != nil && (!bytes.Equal(v.sps, f.SPS) || !bytes.Equal(v.pps, f.PPS))
	if pressure || change {
		if !f.Key {
			s.lostLocked() // never emit deltas after intentionally dropping a reference
			return false, nil
		}
		// This IDR already passed the gate and can start the replacement queue.
		s.rotateLocked()
	}
	v.lastPTS = max(v.lastPTS+1, time.Since(v.since).Microseconds())
	packed.Epoch, packed.TimeUs = s.state.Epoch, v.lastPTS
	v.queue = append(v.queue, packed)
	v.bytes += packed.bytes()
	if f.Key {
		v.needKey = false
		v.sps, v.pps = bytes.Clone(f.SPS), bytes.Clone(f.PPS)
		if c := s.pending; c != nil {
			c.started, c.lastIDR = true, u.ID
		}
	}
	return f.Key, nil
}

// NextFrame does not wait for video, decoder space or I/O. Issuing one AU
// at a time prevents unnoticed caller drops between an IDR and its deltas.
func (s *Session) NextFrame() *Frame {
	if !s.mu.TryLock() {
		return nil // an ingest is validating a large AU; do not block the codec pump
	}
	defer s.mu.Unlock()
	v := &s.video
	if !s.aliveLocked() || len(v.queue) == 0 || v.offered != 0 || len(v.submitted) >= maxReceipts {
		return nil
	}
	f := v.queue[0]
	v.queue[0] = nil
	v.queue = v.queue[1:]
	v.bytes -= f.bytes()
	v.offered = f.TimeUs
	return f
}

// RejectFrame abandons an outstanding AU when a replacement decoder cannot
// start from a delta. Never fake a submission or invalidate a newer offer.
// The existing keyframe watchdog coalesces recovery with packet loss.
func (s *Session) RejectFrame(epoch, pts int64) bool {
	s.wire.Lock()
	defer s.wire.Unlock()
	s.mu.Lock()
	if !s.aliveLocked() || s.state.Epoch != epoch || pts <= 0 || s.video.offered != pts {
		s.mu.Unlock()
		return false
	}
	s.lostLocked()
	s.mu.Unlock()
	return s.releaseHeld() == nil
}

// Submitted records successful queueInputBuffer only. It does not enable input.
func (s *Session) Submitted(epoch, pts int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := &s.video
	if !s.aliveLocked() || s.state.Epoch != epoch || pts <= 0 || v.offered != pts {
		return false
	}
	v.offered = 0
	v.submitted = append(v.submitted, pts)
	return true
}

// Rendered consumes a matching MediaCodec OnFrameRendered PTS; older,
// duplicate, fabricated and previous-epoch callbacks can never authorize input.
func (s *Session) Rendered(epoch, pts int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.aliveLocked() || s.state.Epoch != epoch || pts <= 0 {
		return false
	}
	for i, candidate := range s.video.submitted {
		if candidate == pts {
			s.video.submitted = s.video.submitted[i+1:]
			if s.pending != nil {
				s.state.ActiveDisplay = int(s.pending.reply.Index)
				s.pending = nil
			}
			s.state.Presented = true
			s.deadline = time.Time{}
			return true
		}
	}
	return false
}
