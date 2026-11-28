package nat

import (
	"context"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"
)

// Prototype only: a punch echo can identify a candidate path, but is not
// evidence that both endpoints selected reciprocal mappings. This channel
// never changes the tuple and is not used by desktop or viewing sessions.
const (
	directMagic   = "OGVDC1"
	directVersion = 1

	directKindPayload = 0x01
	directKindPing    = 0x02
	directKindClose   = 0x03
	directKindPong    = 0x04

	directHeaderLen    = len(directMagic) + 1 + 1 + 8
	directMaxDatagram  = 1200
	directGCMOverhead  = 12 + 16 // random nonce prefix and authentication tag
	maxDirectPayload   = directMaxDatagram - directHeaderLen - directGCMOverhead
	directReplayWindow = 64
	directWriteTimeout = 250 * time.Millisecond
	// Go's random-nonce GCM requires no more than 2^32 frames per key.
	directMaxFrames = 1 << 32
)

var (
	errDirectClosed   = errors.New("direct channel is closed")
	errDirectIdle     = errors.New("direct channel heard nothing from the peer")
	errDirectPayload  = errors.New("direct payload exceeds one datagram")
	errDirectReplay   = errors.New("direct frame replayed or too old")
	errDirectFrame    = errors.New("direct frame is malformed")
	errDirectOptions  = errors.New("direct channel needs a punched path, pairing key, fresh epoch and role")
	errDirectKeyLimit = errors.New("direct channel frame limit reached")
)

type directRole uint8

const (
	directController directRole = iota + 1
	directReceiver
)

// DirectOptions authenticates one fixed tuple. Both peers must use the same
// nonzero key and fresh epoch, with exactly one Controller. The channel borrows
// Result.Conn and its punch reader; the caller retains ownership of all sockets.
type DirectOptions struct {
	Context    context.Context
	Result     PunchResult
	Key        ProbeKey
	Epoch      [16]byte
	Controller bool
	Keepalive  time.Duration
	Idle       time.Duration
}

// DirectChannel is the fixed-tuple AEAD datagram transport selected by Punch.
type DirectChannel = directChannel

// DirectStats is a race-free snapshot of wire-level frames and keepalive RTT.
type DirectStats struct {
	BytesSent      uint64
	BytesReceived  uint64
	FramesSent     uint64
	FramesReceived uint64
	LastReceived   time.Time
	RTT            time.Duration
}

type directStats struct {
	bytesSent      atomic.Uint64
	bytesReceived  atomic.Uint64
	framesSent     atomic.Uint64
	framesReceived atomic.Uint64
	lastReceived   atomic.Int64
	rtt            atomic.Int64
}

// OpenDirectChannel starts keepalive and idle supervision without ICE
// renegotiation or changing the verified four-tuple.
func OpenDirectChannel(options DirectOptions) (*DirectChannel, error) {
	ctx := options.Context
	if ctx == nil {
		ctx = context.Background()
	}
	role := directReceiver
	if options.Controller {
		role = directController
	}
	return openDirectChannel(ctx, options.Result, directOptions{
		key: options.Key, epoch: options.Epoch, role: role,
		keepalive: options.Keepalive, idle: options.Idle,
	})
}

type directOptions struct {
	key ProbeKey
	// Each role opens once per epoch. A future signaling integration would
	// have to authenticate the fresh epoch and roles before opening a path.
	epoch     [16]byte
	role      directRole
	keepalive time.Duration
	idle      time.Duration
}

// directChannel carries unreliable, authenticated datagrams. It borrows the
// selected socket's write side and gets input from that socket's punch reader;
// the session, not the channel, must close the sockets returned by Punch.
type directChannel struct {
	ctx    context.Context
	cancel context.CancelCauseFunc
	done   chan struct{}
	conn   net.PacketConn
	peer   netip.AddrPort
	source <-chan punchPacket
	inbox  chan []byte
	tx, rx cipher.AEAD

	writeMu sync.Mutex
	sendSeq uint64
	// The reader is the only consumer of the replay window.
	recvTop  uint64
	recvBits uint64
	stats    directStats
}

func directCiphers(options directOptions) (tx, rx cipher.AEAD, err error) {
	if options.key == (ProbeKey{}) || options.epoch == ([16]byte{}) ||
		(options.role != directController && options.role != directReceiver) {
		return nil, nil, errDirectOptions
	}
	derive := func(direction string) (cipher.AEAD, error) {
		value, err := hkdf.Key(sha256.New, options.key[:], options.epoch[:], "OpenGV fixed UDP / 1 / "+direction, len(ProbeKey{}))
		if err != nil {
			return nil, err
		}
		return probeAEAD(ProbeKey(value))
	}
	controllerToReceiver, err := derive("controller to receiver")
	if err != nil {
		return nil, nil, err
	}
	receiverToController, err := derive("receiver to controller")
	if err != nil {
		return nil, nil, err
	}
	if options.role == directController {
		return controllerToReceiver, receiverToController, nil
	}
	return receiverToController, controllerToReceiver, nil
}

func openDirectChannel(ctx context.Context, result PunchResult, options directOptions) (*directChannel, error) {
	path := result.path
	if path == nil || path.conn == nil || path.packets == nil || !path.peer.IsValid() || path.peer.Port() == 0 {
		return nil, errDirectOptions
	}
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	tx, rx, err := directCiphers(options)
	if err != nil {
		return nil, err
	}
	if options.keepalive <= 0 {
		options.keepalive = 2 * time.Second
	}
	if options.idle <= 0 {
		options.idle = 8 * time.Second
	}
	if options.idle <= options.keepalive {
		return nil, errDirectOptions
	}
	if !path.claimed.CompareAndSwap(false, true) {
		return nil, errDirectOptions
	}
	ctx, cancel := context.WithCancelCause(ctx)
	channel := &directChannel{
		ctx: ctx, cancel: cancel, done: make(chan struct{}),
		conn: path.conn, peer: normalizeDirectAddr(path.peer), source: path.packets,
		inbox: make(chan []byte, 32), tx: tx, rx: rx,
	}
	go channel.run(options.keepalive, options.idle)
	return channel, nil
}

func normalizeDirectAddr(addr netip.AddrPort) netip.AddrPort {
	return netip.AddrPortFrom(addr.Addr().Unmap(), addr.Port())
}

func (c *directChannel) seal(kind byte, payload []byte) ([]byte, error) {
	if c.sendSeq >= directMaxFrames {
		return nil, errDirectKeyLimit
	}
	c.sendSeq++
	header := make([]byte, 0, directHeaderLen+directGCMOverhead+len(payload))
	header = append(header, directMagic...)
	header = append(header, directVersion, kind)
	header = binary.BigEndian.AppendUint64(header, c.sendSeq)
	return c.tx.Seal(header, nil, payload, header), nil
}

func (c *directChannel) writeLocked(kind byte, payload []byte) error {
	frame, err := c.seal(kind, payload)
	if err != nil {
		return err
	}
	if err := c.conn.SetWriteDeadline(time.Now().Add(directWriteTimeout)); err != nil {
		return err
	}
	defer c.conn.SetWriteDeadline(time.Time{})
	n, err := c.conn.WriteTo(frame, net.UDPAddrFromAddrPort(c.peer))
	if err == nil && n != len(frame) {
		return io.ErrShortWrite
	}
	if err == nil {
		c.stats.bytesSent.Add(uint64(n))
		c.stats.framesSent.Add(1)
	}
	return err
}

func (c *directChannel) send(kind byte, payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if err := context.Cause(c.ctx); err != nil {
		return err
	}
	if err := c.writeLocked(kind, payload); err != nil {
		c.cancel(err)
		return err
	}
	return nil
}

func (c *directChannel) Send(payload []byte) error {
	if len(payload) > maxDirectPayload {
		return errDirectPayload
	}
	return c.send(directKindPayload, payload)
}

// Receive consumes one datagram. A short buffer discards it and reports the
// error rather than returning a partially authenticated application message.
func (c *directChannel) Receive(buffer []byte) (int, error) {
	select {
	case <-c.ctx.Done():
		return 0, context.Cause(c.ctx)
	case payload := <-c.inbox:
		if err := context.Cause(c.ctx); err != nil {
			return 0, err
		}
		if len(buffer) < len(payload) {
			return 0, io.ErrShortBuffer
		}
		return copy(buffer, payload), nil
	}
}

// Close stops the local channel, then sends one best-effort close frame. It
// waits for the channel loop and outstanding writes, but never closes the
// caller's socket. A lost close frame is covered by the peer's idle timer.
func (c *directChannel) Close() error {
	c.writeMu.Lock()
	if c.ctx.Err() == nil {
		c.cancel(errDirectClosed)
		_ = c.writeLocked(directKindClose, nil)
	}
	c.writeMu.Unlock()
	<-c.done
	return nil
}

// Stats returns counters for authenticated frames on the selected tuple.
func (c *directChannel) Stats() DirectStats {
	stats := DirectStats{
		BytesSent: c.stats.bytesSent.Load(), BytesReceived: c.stats.bytesReceived.Load(),
		FramesSent: c.stats.framesSent.Load(), FramesReceived: c.stats.framesReceived.Load(),
		RTT: time.Duration(c.stats.rtt.Load()),
	}
	if nanos := c.stats.lastReceived.Load(); nanos != 0 {
		stats.LastReceived = time.Unix(0, nanos)
	}
	return stats
}

func (c *directChannel) run(keepalive, idle time.Duration) {
	defer close(c.done)
	defer func() {
		c.writeMu.Lock()
		c.writeMu.Unlock()
	}()
	ticker := time.NewTicker(keepalive)
	defer ticker.Stop()
	pings := make(map[[8]byte]time.Time)
	var pingSequence uint64
	timer := time.NewTimer(idle)
	defer timer.Stop()
	for c.ctx.Err() == nil {
		select {
		case <-c.ctx.Done():
			return
		case <-timer.C:
			c.cancel(errDirectIdle)
			return
		case <-ticker.C:
			pingSequence++
			var stamp [8]byte
			binary.BigEndian.PutUint64(stamp[:], pingSequence)
			if len(pings) >= directReplayWindow {
				for token := range pings {
					delete(pings, token)
					break
				}
			}
			pings[stamp] = time.Now()
			if err := c.send(directKindPing, stamp[:]); err != nil {
				return
			}
		case packet, ok := <-c.source:
			if !ok {
				c.cancel(errDirectClosed)
				return
			}
			if normalizeDirectAddr(packet.from) != c.peer {
				continue
			}
			kind, payload, err := c.openFrame(packet.data)
			if err != nil {
				continue
			}
			now := time.Now()
			c.stats.bytesReceived.Add(uint64(len(packet.data)))
			c.stats.framesReceived.Add(1)
			c.stats.lastReceived.Store(now.UnixNano())
			if kind == directKindClose {
				c.cancel(errDirectClosed)
				return
			}
			timer.Reset(idle)
			switch kind {
			case directKindPing:
				if len(payload) == 8 {
					if err := c.send(directKindPong, payload); err != nil {
						return
					}
				}
			case directKindPong:
				var token [8]byte
				copy(token[:], payload)
				if sent, found := pings[token]; found {
					// The monotonic clock can round a loopback round trip to zero; a
					// measured RTT still has to differ from "never measured".
					rtt := max(time.Since(sent), time.Nanosecond)
					c.stats.rtt.Store(int64(rtt))
					delete(pings, token)
				}
			}
			if kind == directKindPayload {
				select {
				case c.inbox <- payload:
				default: // bounded queue: unreliable payloads may be dropped
				}
			}
		}
	}
}

func (c *directChannel) openFrame(frame []byte) (byte, []byte, error) {
	if len(frame) < directHeaderLen+c.rx.Overhead() || len(frame) > directMaxDatagram ||
		string(frame[:len(directMagic)]) != directMagic || frame[len(directMagic)] != directVersion {
		return 0, nil, errDirectFrame
	}
	kind := frame[len(directMagic)+1]
	if kind != directKindPayload && kind != directKindPing && kind != directKindClose && kind != directKindPong {
		return 0, nil, errDirectFrame
	}
	header := frame[:directHeaderLen]
	// Random-nonce GCM derives its nonce from the ciphertext prefix.
	payload, err := c.rx.Open(nil, nil, frame[directHeaderLen:], header)
	if err != nil {
		return 0, nil, err
	}
	if kind == directKindClose && len(payload) != 0 || kind == directKindPing && len(payload) != 0 && len(payload) != 8 || kind == directKindPong && len(payload) != 8 {
		return 0, nil, errDirectFrame
	}
	seq := binary.BigEndian.Uint64(header[directHeaderLen-8:])
	if !c.acceptSeq(seq) {
		return 0, nil, errDirectReplay
	}
	return kind, payload, nil
}

func (c *directChannel) acceptSeq(seq uint64) bool {
	if seq == 0 || seq > directMaxFrames {
		return false
	}
	if seq > c.recvTop {
		shift := seq - c.recvTop
		if shift >= directReplayWindow {
			c.recvBits = 0
		} else {
			c.recvBits <<= shift
		}
		c.recvBits |= 1
		c.recvTop = seq
		return true
	}
	age := c.recvTop - seq
	if age >= directReplayWindow {
		return false
	}
	mask := uint64(1) << age
	if c.recvBits&mask != 0 {
		return false
	}
	c.recvBits |= mask
	return true
}
