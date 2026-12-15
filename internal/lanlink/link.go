package lanlink

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"opengv/internal/desktopcore"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

const (
	controlWriteTimeout = 2 * time.Second
	punchInterval       = 100 * time.Millisecond
	punchWindow         = 11 * time.Second
)

var (
	errUnknownControl = errors.New("lanlink: 控制流出现未知消息")
	errControlTooLong = errors.New("lanlink: 控制消息超出长度上限")
	errControllerSent = errors.New("lanlink: 控制器不发送媒体或输入")
)

// Link is one LAN desktop session: the authenticated TCP control stream plus the
// two media sockets the host announced. It implements nat.DesktopLink, so the
// mobile session code above it does not know whether media arrived over ICE or
// over a plain LAN socket.
type Link struct {
	addr      string
	ctrl      net.Conn
	video     *net.UDPConn
	audio     *net.UDPConn
	setup     desktopcore.MediaSetup
	peerName  string
	watchOnly bool

	ctx    context.Context
	cancel context.CancelCauseFunc
	done   chan struct{}
	// first closes when the first media datagram arrives, which ends punching.
	first     chan struct{}
	closeOnce sync.Once
	mediaOnce sync.Once
	writeMu   sync.Mutex
}

var _ nat.DesktopLink = (*Link)(nil)

// Setup returns the negotiated media parameters. It is immutable after Dial, and
// it is what mobilelive.OpenWith consumes.
func (l *Link) Setup() desktopcore.MediaSetup { return l.setup }

// PeerName is the host device name, empty when the host did not send one.
func (l *Link) PeerName() string { return l.peerName }

// Addr is the normalized control endpoint this link dialed.
func (l *Link) Addr() string { return l.addr }

// ReadControl returns one complete host message. The payload is exactly the
// bytes a WebRTC data channel would deliver, so variable-length messages keep
// their 4-byte length prefix.
func (l *Link) ReadControl(ctx context.Context) (nat.DesktopMessage, error) {
	if err := l.closed(); err != nil {
		return nat.DesktopMessage{}, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := l.setReadDeadline(ctx); err != nil {
		return nat.DesktopMessage{}, l.readFailure(ctx, err)
	}
	typ, err := proto.ReadType(l.ctrl)
	if err != nil {
		return nat.DesktopMessage{}, l.readFailure(ctx, err)
	}
	body, err := readControlBody(l.ctrl, typ)
	if err != nil {
		// A stream cannot resynchronise after a bad length, so an unknown or
		// oversized message ends the link instead of being skipped.
		l.fail(fmt.Errorf("读取控制消息 %d：%w", typ, err))
		return nat.DesktopMessage{}, fmt.Errorf("%w: 读取控制消息 %d：%w", ErrIncompatible, typ, err)
	}
	if l.watchOnly && !proto.WatchHostControl(typ) {
		l.fail(fmt.Errorf("仅观看会话收到意外控制消息：%d", typ))
		return nat.DesktopMessage{}, fmt.Errorf("%w: 仅观看会话收到意外控制消息：%d", ErrIncompatible, typ)
	}
	return nat.DesktopMessage{Type: typ, Payload: body}, nil
}

// WriteControl sends one control message. It never queues: a partial frame would
// desynchronise the stream, so a failed write closes the link.
func (l *Link) WriteControl(ctx context.Context, typ uint32, body []byte) error {
	if err := l.closed(); err != nil {
		return err
	}
	if l.watchOnly && !proto.WatchClientControl(typ) {
		return fmt.Errorf("仅观看会话不支持发送控制消息 %d", typ)
	}
	l.writeMu.Lock()
	defer l.writeMu.Unlock()
	deadline := time.Now().Add(controlWriteTimeout)
	if ctx != nil {
		if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
			deadline = d
		}
	}
	if err := l.ctrl.SetWriteDeadline(deadline); err != nil {
		return err
	}
	if err := proto.WriteMsg(l.ctrl, typ, body); err != nil {
		l.fail(fmt.Errorf("发送控制消息 %d：%w", typ, err))
		return fmt.Errorf("%w: 发送控制消息 %d：%v", ErrUnreachable, typ, err)
	}
	return nil
}

// ReadVideoFragment returns one raw media datagram, header included. The host
// writes the same bytes it would put on the data channel, so no reassembly
// happens here.
func (l *Link) ReadVideoFragment(ctx context.Context) ([]byte, error) {
	return l.readDatagram(ctx, l.video)
}

// ReadAudioPacket returns one raw audio datagram, header included.
func (l *Link) ReadAudioPacket(ctx context.Context) ([]byte, error) {
	return l.readDatagram(ctx, l.audio)
}

// Pool only the receive scratch. Each in-flight read needs its own buffer,
// and the caller keeps an independent copy of the bytes actually received.
var datagramBuffers = sync.Pool{
	New: func() any { return new([maxDatagram]byte) },
}

func (l *Link) readDatagram(ctx context.Context, conn *net.UDPConn) ([]byte, error) {
	if conn == nil {
		return nil, nat.ErrDesktopClosed
	}
	if err := l.closed(); err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	buffer := datagramBuffers.Get().(*[maxDatagram]byte)
	defer datagramBuffers.Put(buffer)
	for {
		deadline := time.Time{}
		if d, ok := ctx.Deadline(); ok {
			deadline = d
		}
		if err := conn.SetReadDeadline(deadline); err != nil {
			return nil, err
		}
		n, err := conn.Read(buffer[:])
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if closed := l.closed(); closed != nil {
				return nil, closed
			}
			return nil, err
		}
		if n == 0 {
			continue
		}
		l.mediaOnce.Do(func() { close(l.first) })
		return append([]byte(nil), buffer[:n]...), nil
	}
}

// WriteVideoFrame is unused by a controller; media always flows host to phone.
func (l *Link) WriteVideoFrame(ctx context.Context, id uint16, frame []byte) error {
	return errControllerSent
}

// WriteAudioPacket is unused by a controller; audio always flows host to phone.
func (l *Link) WriteAudioPacket(ctx context.Context, b []byte) error {
	return errControllerSent
}

// Route reports the LAN path the control connection actually reached: two host
// candidates on one address family, no relay and no reflexive mapping.
func (l *Link) Route() (nat.ProbeResult, error) {
	if err := l.closed(); err != nil {
		return nat.ProbeResult{}, err
	}
	return nat.ProbeResult{
		Route:           "direct",
		LocalCandidate:  "host",
		RemoteCandidate: "host",
		AddressFamily:   l.addressFamily(),
	}, nil
}

func (l *Link) addressFamily() string {
	if a, ok := l.ctrl.RemoteAddr().(*net.TCPAddr); ok && a.IP != nil && a.IP.To4() == nil {
		return "IPv6"
	}
	return "IPv4"
}

// LocalCandidates counts the one local host candidate this link opened.
func (l *Link) LocalCandidates() nat.LocalCandidateSet {
	set := nat.LocalCandidateSet{Host: 1}
	if l.addressFamily() == "IPv6" {
		set.IPv6 = 1
	} else {
		set.IPv4 = 1
	}
	return set
}

// DirectOnly reports that this link never used a relay: it dialed the address
// the user typed.
func (l *Link) DirectOnly() bool { return true }

// Done closes when the link is closed or has failed.
func (l *Link) Done() <-chan struct{} { return l.done }

// Close releases every socket. It is idempotent and safe before Dial returns.
func (l *Link) Close() {
	l.closeOnce.Do(func() {
		l.cancel(nil)
		if l.ctrl != nil {
			_ = l.ctrl.Close()
		}
		if l.video != nil {
			_ = l.video.Close()
		}
		if l.audio != nil {
			_ = l.audio.Close()
		}
		close(l.done)
	})
}

// fail records the cause and then closes, so a reader blocked in Close sees it.
func (l *Link) fail(err error) {
	l.cancel(err)
	l.Close()
}

func (l *Link) closed() error {
	select {
	case <-l.done:
		return nat.ErrDesktopClosed
	default:
		return nil
	}
}

// readFailure keeps a cancelled context and a closed link distinguishable from a
// socket-level error, because the phone words those three differently.
func (l *Link) readFailure(ctx context.Context, err error) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	if closed := l.closed(); closed != nil {
		return closed
	}
	l.fail(err)
	return fmt.Errorf("%w: 控制连接已断开：%v", ErrUnreachable, err)
}

func (l *Link) setReadDeadline(ctx context.Context) error {
	deadline := time.Time{}
	if d, ok := ctx.Deadline(); ok {
		deadline = d
	}
	return l.ctrl.SetReadDeadline(deadline)
}

// punch registers these sockets with the host's NAT mapping, exactly as the
// desktop controller does, and stops at the first media datagram or after 11s.
// The first-frame timeout reports the user-visible failure, as it does there.
func (l *Link) punch(binding proto.MediaBinding) {
	video, audio := binding.Punch(proto.PunchVideo), binding.Punch(proto.PunchAudio)
	tick := time.NewTicker(punchInterval)
	defer tick.Stop()
	until := time.NewTimer(punchWindow)
	defer until.Stop()
	for {
		if l.video != nil {
			if _, err := l.video.Write(video); err != nil {
				return
			}
		}
		if l.audio != nil {
			if _, err := l.audio.Write(audio); err != nil {
				return
			}
		}
		select {
		case <-l.ctx.Done():
			return
		case <-l.first:
			return
		case <-until.C:
			return
		case <-tick.C:
		}
	}
}

// Fixed bodies: the message carries no length prefix of its own.
var controlFixed = map[uint32]int{
	proto.CtrlPong:            0,
	proto.CtrlBitrate:         4,
	proto.CtrlQualityResult:   proto.QualityMessageSize,
	proto.CtrlQualityApplied:  proto.QualitySettingsSize,
	proto.CtrlDisplayModeOK:   16,
	proto.CtrlDisplaySwitched: proto.DisplaySwitchResultSize,
	proto.CtrlPrivacyOK:       8,
	proto.CtrlSASResult:       4,
	proto.CtrlPowerResult:     4,
	proto.CtrlMediaBinding:    proto.MediaBindingSize,
}

// Variable bodies: a 4-byte length prefix followed by that many bytes.
var controlBlob = map[uint32]int{
	proto.CtrlHostInfo:       256,
	proto.CtrlPeerInfo:       8192,
	proto.CtrlVideoCodecData: 8192,
	proto.CtrlClipText:       1 << 20,
	proto.CtrlClipImage:      8 << 20,
	proto.CtrlPunchAnswer:    512,
	proto.CtrlTerminalData:   toolChunkBytes,
	proto.CtrlPortMapData:    4 + toolChunkBytes,
	proto.CtrlSvcData:        toolChunkBytes,
}

// Fixed-size bodies that still travel with the blob prefix.
var controlExact = map[uint32]int{
	proto.CtrlTerminalClose: 0,
	proto.CtrlPortMapClose:  8,
	proto.CtrlPortMapResult: 8,
}

const toolChunkBytes = 8 << 10

func readControlBody(r io.Reader, typ uint32) ([]byte, error) {
	if size, ok := controlFixed[typ]; ok {
		return proto.ReadN(r, size)
	}
	if max, ok := controlBlob[typ]; ok {
		return readBlobBody(r, max, -1)
	}
	if exact, ok := controlExact[typ]; ok {
		return readBlobBody(r, exact, exact)
	}
	return nil, fmt.Errorf("%w：%d", errUnknownControl, typ)
}

// readBlobBody reads a prefixed body and returns it with the prefix intact.
func readBlobBody(r io.Reader, max, exact int) ([]byte, error) {
	header, err := proto.ReadN(r, 4)
	if err != nil {
		return nil, err
	}
	n := int(binary.LittleEndian.Uint32(header))
	if n > max || (exact >= 0 && n != exact) {
		return nil, fmt.Errorf("%w：%d 字节（上限 %d）", errControlTooLong, n, max)
	}
	body := make([]byte, 4+n)
	copy(body, header)
	if n > 0 {
		if _, err := io.ReadFull(r, body[4:]); err != nil {
			return nil, err
		}
	}
	return body, nil
}
