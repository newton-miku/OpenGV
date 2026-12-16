package nat

import (
	"context"
	"encoding/binary"
	"errors"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"opengv/internal/proto"
)

// A DirectPeer carries one desktop session over the punched four-tuple instead
// of ICE. The messages inside each datagram keep the formats *DesktopPeer uses,
// so the session above the link does not change when a punch succeeds:
//
//	[1][typ u32][body]                        one control message
//	[2][video fragment header + payload]      one video fragment
//	[3][audio packet]                         one audio packet
//	[4][id u16][idx u16][count u16][size u16] one control fragment
//
// The punched transport is a datagram path, so video and audio are droppable
// and control messages above directControlMax are refused instead of being
// buffered without bound.
const (
	directLinkControl  = byte(1)
	directLinkVideo    = byte(2)
	directLinkAudio    = byte(3)
	directLinkFragment = byte(4)

	directControlChunk  = 1100
	directControlMax    = 60 << 10
	directFragmentTTL   = 5 * time.Second
	directFragmentCount = directControlMax/directControlChunk + 1
	directLinkQueue     = 64
)

var (
	// ErrDirectMessageTooLarge reports a control message that would need a
	// reliable stream rather than the punched datagram path.
	ErrDirectMessageTooLarge = errors.New("control message does not fit the punched transport")
	errDirectFragment        = errors.New("direct control fragment is malformed")
)

// DirectPeer implements DesktopLink on top of one DirectChannel.
type DirectPeer struct {
	ch         *DirectChannel
	controller bool
	local      netip.AddrPort
	remote     netip.AddrPort

	messages chan DesktopMessage
	video    chan []byte
	audio    chan []byte

	done      chan struct{}
	closeOnce sync.Once
	stats     *NetworkStats

	writeMu sync.Mutex
	videoMu sync.Mutex
	audioMu sync.Mutex

	fragMu   sync.Mutex
	frags    map[uint16]*directReassembly
	nextFrag atomic.Uint32
	dropped  atomic.Uint64
}

type directReassembly struct {
	typ    uint32
	parts  [][]byte
	count  int
	size   int
	filled int
	at     time.Time
}

// NewDirectPeer starts reading the punched channel. The caller keeps ownership
// of the punch sockets and closes them after Close returns.
func NewDirectPeer(ch *DirectChannel, controller bool, local, remote netip.AddrPort) *DirectPeer {
	p := &DirectPeer{
		ch: ch, controller: controller, local: normalizeDirectAddr(local), remote: normalizeDirectAddr(remote),
		messages: make(chan DesktopMessage, directLinkQueue),
		video:    make(chan []byte, directLinkQueue),
		audio:    make(chan []byte, directLinkQueue),
		done:     make(chan struct{}),
		stats:    NewNetworkStats(300),
		frags:    make(map[uint16]*directReassembly),
	}
	go p.read()
	return p
}

func (p *DirectPeer) check() error {
	select {
	case <-p.done:
		return ErrDesktopClosed
	default:
		return nil
	}
}

func (p *DirectPeer) read() {
	buffer := make([]byte, maxDirectPayload)
	for {
		n, err := p.ch.Receive(buffer)
		if err != nil {
			p.Close()
			return
		}
		if n < 1 {
			continue
		}
		switch buffer[0] {
		case directLinkControl:
			// One kind byte and a uint32 type. Ping, pong and keyframe
			// requests intentionally have no body.
			if n < 5 {
				continue
			}
			p.deliver(buffer[1:5], buffer[5:n])
		case directLinkVideo:
			if p.controller && validDesktopVideo(buffer[1:n]) {
				p.push(p.video, buffer[1:n])
			}
		case directLinkAudio:
			if p.controller && validDesktopAudio(buffer[1:n]) {
				p.push(p.audio, buffer[1:n])
			}
		case directLinkFragment:
			p.fragment(buffer[1:n])
		}
	}
}

// push copies one media packet. Media is droppable: a full queue loses the
// packet instead of stalling the read loop.
func (p *DirectPeer) push(ch chan []byte, data []byte) {
	packet := append([]byte(nil), data...)
	select {
	case ch <- packet:
	default:
		p.dropped.Add(1)
	}
}

// deliver validates one complete control message and queues it. Losing a
// discrete input would leave a remote button held, so a full queue closes the
// link exactly like the ICE transport does.
func (p *DirectPeer) deliver(head []byte, body []byte) {
	typ := binary.LittleEndian.Uint32(head)
	if !validDesktopMessage(!p.controller, typ, body) {
		return
	}
	select {
	case p.messages <- DesktopMessage{Type: typ, Payload: append([]byte(nil), body...)}:
	default:
		p.Close()
	}
}

func (p *DirectPeer) fragment(data []byte) {
	if len(data) < 8 {
		return
	}
	id := binary.LittleEndian.Uint16(data)
	idx := int(binary.LittleEndian.Uint16(data[2:]))
	count := int(binary.LittleEndian.Uint16(data[4:]))
	size := int(binary.LittleEndian.Uint16(data[6:]))
	chunk := data[8:]
	if count < 1 || count > directFragmentCount || idx >= count || size != len(chunk) ||
		idx*(directControlChunk)+size > directControlMax {
		return
	}
	p.fragMu.Lock()
	now := time.Now()
	for key, entry := range p.frags {
		if now.Sub(entry.at) > directFragmentTTL {
			delete(p.frags, key)
		}
	}
	entry := p.frags[id]
	if entry == nil {
		entry = &directReassembly{parts: make([][]byte, count), count: count}
		p.frags[id] = entry
	}
	if entry.count != count || entry.parts[idx] != nil {
		p.fragMu.Unlock()
		return
	}
	entry.parts[idx] = append([]byte(nil), chunk...)
	entry.size += size
	entry.filled++
	entry.at = now
	complete := entry.filled == entry.count
	var whole []byte
	if complete {
		whole = make([]byte, 0, entry.size)
		for _, part := range entry.parts {
			whole = append(whole, part...)
		}
		delete(p.frags, id)
	}
	p.fragMu.Unlock()
	if !complete {
		return
	}
	if len(whole) < 4 {
		return
	}
	p.deliver(whole[:4], whole[4:])
}

func (p *DirectPeer) WriteControl(ctx context.Context, typ uint32, body []byte) error {
	// Keep the size error for well-framed legacy clipboard writes. Both
	// routes now share the smaller text budget even after reassembly.
	if typ == proto.CtrlClipText && len(body) > 4+proto.DesktopClipboardBytes && desktopBlob(body, 1<<20) {
		return ErrDirectMessageTooLarge
	}
	if !validDesktopMessage(p.controller, typ, body) {
		return errDesktopMessage
	}
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if err := p.check(); err != nil {
		return err
	}
	if err := context.Cause(ctx); err != nil {
		return err
	}
	message := make([]byte, 4+len(body))
	binary.LittleEndian.PutUint32(message, typ)
	copy(message[4:], body)
	if 1+len(message) <= maxDirectPayload {
		return p.send(append([]byte{directLinkControl}, message...))
	}
	if len(message) > directControlMax {
		return ErrDirectMessageTooLarge
	}
	id := uint16(p.nextFrag.Add(1))
	count := (len(message) + directControlChunk - 1) / directControlChunk
	for index := 0; index < count; index++ {
		part := message[index*directControlChunk : min(len(message), (index+1)*directControlChunk)]
		fragment := make([]byte, 9+len(part))
		fragment[0] = directLinkFragment
		binary.LittleEndian.PutUint16(fragment[1:], id)
		binary.LittleEndian.PutUint16(fragment[3:], uint16(index))
		binary.LittleEndian.PutUint16(fragment[5:], uint16(count))
		binary.LittleEndian.PutUint16(fragment[7:], uint16(len(part)))
		copy(fragment[9:], part)
		if err := p.send(fragment); err != nil {
			return err
		}
	}
	return nil
}

func (p *DirectPeer) send(frame []byte) error {
	if err := p.ch.Send(frame); err != nil {
		if isDirectTimeout(err) {
			p.dropped.Add(1)
			return ErrDesktopBackpressure
		}
		p.Close()
		return err
	}
	return nil
}

func isDirectTimeout(err error) bool {
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, errDirectPayload)
}

func (p *DirectPeer) ReadControl(ctx context.Context) (DesktopMessage, error) {
	if err := p.check(); err != nil {
		return DesktopMessage{}, err
	}
	select {
	case m := <-p.messages:
		return m, p.check()
	case <-ctx.Done():
		return DesktopMessage{}, ctx.Err()
	case <-p.done:
		return DesktopMessage{}, ErrDesktopClosed
	}
}

func (p *DirectPeer) WriteVideoFrame(ctx context.Context, id uint16, frame []byte) error {
	return p.WritePacedVideo(ctx, id, frame, 0, 0)
}

// Split large frames into at most three bursts. The budget includes time
// already spent encrypting and sending; never carry debt into the next frame.
func videoSpread(size int, kbps, fps int32) time.Duration {
	if size < 32*1024 || kbps < 1000 || fps < 30 {
		return 0
	}
	return min(2*time.Millisecond, time.Second/time.Duration(fps)/4, time.Duration(size)*8*time.Millisecond/time.Duration(kbps)/3)
}
func (p *DirectPeer) WritePacedVideo(ctx context.Context, id uint16, frame []byte, kbps, fps int32) error {
	if p.controller || len(frame) == 0 || len(frame) > desktopChunk*desktopMaxChunks {
		return errDesktopMessage
	}
	p.videoMu.Lock()
	defer p.videoMu.Unlock()
	if err := p.check(); err != nil {
		return err
	}
	count := (len(frame) + desktopChunk - 1) / desktopChunk
	spread := videoSpread(len(frame), kbps, fps)
	start := time.Now()
	datagram := make([]byte, 11+desktopChunk)
	datagram[0] = directLinkVideo
	binary.LittleEndian.PutUint16(datagram[1:], proto.VideoMagic)
	binary.LittleEndian.PutUint16(datagram[3:], id)
	binary.LittleEndian.PutUint16(datagram[7:], uint16(count))
	for index := 0; index < count; index++ {
		if err := context.Cause(ctx); err != nil {
			return err
		}
		if spread >= time.Millisecond && (index == count/3 || index == 2*count/3) {
			target := spread
			if index == count/3 {
				target /= 2
			}
			if delay := target - time.Since(start); delay >= 400*time.Microsecond {
				timer := time.NewTimer(delay)
				select {
				case <-timer.C:
				case <-ctx.Done():
					timer.Stop()
					return context.Cause(ctx)
				}
			}
		}
		part := frame[index*desktopChunk : min(len(frame), (index+1)*desktopChunk)]
		binary.LittleEndian.PutUint16(datagram[5:], uint16(index))
		binary.LittleEndian.PutUint16(datagram[9:], uint16(len(part)))
		copy(datagram[11:], part)
		if err := p.send(datagram[:11+len(part)]); err != nil {
			return err
		}
	}
	return nil
}

func (p *DirectPeer) WriteAudioPacket(ctx context.Context, b []byte) error {
	if p.controller || !validDesktopAudio(b) {
		return errDesktopMessage
	}
	p.audioMu.Lock()
	defer p.audioMu.Unlock()
	if err := p.check(); err != nil {
		return err
	}
	if 1+len(b) > maxDirectPayload {
		p.dropped.Add(1)
		return ErrDesktopBackpressure
	}
	return p.send(append([]byte{directLinkAudio}, b...))
}

func (p *DirectPeer) ReadVideoFragment(ctx context.Context) ([]byte, error) {
	if !p.controller {
		return nil, errDesktopMessage
	}
	return p.readMedia(ctx, p.video)
}

func (p *DirectPeer) ReadAudioPacket(ctx context.Context) ([]byte, error) {
	if !p.controller {
		return nil, errDesktopMessage
	}
	return p.readMedia(ctx, p.audio)
}

func (p *DirectPeer) readMedia(ctx context.Context, packets chan []byte) ([]byte, error) {
	if err := p.check(); err != nil {
		return nil, err
	}
	select {
	case b := <-packets:
		return b, p.check()
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.done:
		return nil, ErrDesktopClosed
	}
}

// Route reports the punched tuple. Both endpoints learned their own mapping
// from STUN and the peer's mapping from the authenticated probe, so the local
// side is server-reflexive and the remote side is peer-reflexive; neither is a
// relay.
func (p *DirectPeer) Route() (ProbeResult, error) {
	if err := p.check(); err != nil {
		return ProbeResult{}, err
	}
	family := "unknown"
	switch {
	case p.local.Addr().Is4() && p.remote.Addr().Is4():
		family = "IPv4"
	case p.local.Addr().Is6() && p.remote.Addr().Is6():
		family = "IPv6"
	case p.local.IsValid() && p.remote.IsValid():
		family = "mixed"
	}
	stats := p.ch.Stats()
	return ProbeResult{Route: "direct", LocalCandidate: "srflx", RemoteCandidate: "prflx", AddressFamily: family, EchoRTT: stats.RTT}, nil
}

// LocalCandidates counts the mappings this peer actually used: one observed
// mapping on each side of the punched path.
func (p *DirectPeer) LocalCandidates() LocalCandidateSet {
	set := LocalCandidateSet{ServerReflexive: 1, PeerReflexive: 1}
	if p.local.Addr().Is4() {
		set.IPv4 = 1
	} else {
		set.IPv6 = 1
	}
	return set
}

// DirectOnly reports that this link never used a relay.
func (p *DirectPeer) DirectOnly() bool { return true }

func (p *DirectPeer) Done() <-chan struct{} { return p.done }

func (p *DirectPeer) Close() {
	p.closeOnce.Do(func() {
		close(p.done)
		_ = p.ch.Close()
	})
}

// GetNetworkStats returns current network performance metrics
func (dp *DirectPeer) GetNetworkStats() AggregatedStats {
	if dp.stats == nil {
		return AggregatedStats{}
	}
	return dp.stats.GetMetrics()
}

var _ DesktopLink = (*DirectPeer)(nil)
