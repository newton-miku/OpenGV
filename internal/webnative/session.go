package webnative

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"opengv/internal/proto"
)

// Session is created only by Dial, after the complete admission exchange.
type Session struct {
	info         Info
	ctrl         net.Conn
	video, audio *net.UDPConn
	binding      proto.MediaBinding
	codec        parameterSets // owned by the sole video worker after negotiation
	done         chan struct{}
	closed       sync.Once
	pumping      atomic.Bool
	writeMu      sync.Mutex // entire TCP frames, including their header
	lastKey      time.Time  // guarded by writeMu
}

func (s *Session) Info() Info { return s.info }

// Close interrupts all native reads and writes, including partial TCP frames.
// The native host releases held buttons/keys when this control socket closes.
func (s *Session) Close() {
	s.closed.Do(func() {
		close(s.done)
		_ = s.ctrl.Close()
		if s.video != nil {
			_ = s.video.Close()
		}
		if s.audio != nil {
			_ = s.audio.Close()
		}
	})
}

// Input is deliberately not a raw control-message API. The browser adapter
// translates allowlisted DOM codes; this boundary also checks wire shapes.
func (s *Session) Input(event proto.InputEvent) error {
	if !allowedInput(event) {
		return errors.New("不支持的输入事件")
	}
	return s.send(proto.CtrlInputEvent, event.Marshal())
}

func allowedInput(e proto.InputEvent) bool {
	bit := func(n int32) bool { return n == 0 || n == 1 }
	switch e.Type {
	case proto.InMouseAbs:
		return 0 <= e.P1 && e.P1 <= 65535 && 0 <= e.P2 && e.P2 <= 65535 && e.P3 == 0 && e.P4 == 0
	case proto.InMouseBtn:
		return 1 <= e.P1 && e.P1 <= 3 && bit(e.P2) && e.P3 == 0 && e.P4 == 0
	case proto.InMouseWheel:
		return e.P1 != 0 && -360 <= e.P1 && e.P1 <= 360 && e.P1%120 == 0 && e.P2 == 0 && e.P3 == 0 && e.P4 == 0
	case proto.InKey:
		return 0 <= e.P1 && e.P1 <= 255 && 0 <= e.P2 && e.P2 <= 255 && (e.P1 != 0 || e.P2 != 0) && bit(e.P3) && bit(e.P4)
	}
	return false
}

func (s *Session) RequestKeyframe() error { return s.send(proto.CtrlKeyframe, nil) }

func (s *Session) send(typ uint32, payload []byte) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	select {
	case <-s.done:
		return net.ErrClosed
	default:
	}
	now := time.Now()
	if typ == proto.CtrlKeyframe {
		if now.Sub(s.lastKey) < 400*time.Millisecond {
			return nil
		}
		s.lastKey = now
	}
	if s.ctrl.SetWriteDeadline(now.Add(2*time.Second)) != nil || proto.WriteMsg(s.ctrl, typ, payload) != nil {
		s.Close() // a partial control frame is not recoverable
		return errTransport
	}
	return nil
}

func (s *Session) punch() error {
	deadline := time.Now().Add(time.Second)
	for _, p := range []struct {
		c      *net.UDPConn
		marker byte
	}{{s.video, proto.PunchVideo}, {s.audio, proto.PunchAudio}} {
		if err := p.c.SetWriteDeadline(deadline); err != nil {
			return errTransport
		}
		data := s.binding.Punch(p.marker)
		n, err := p.c.Write(data)
		if err != nil || n != len(data) {
			return errTransport
		}
	}
	return nil
}

// Pump blocks until cancellation, a failed callback, or native transport loss.
// onFrame runs synchronously; it must honor a bounded write deadline. There is
// no unbounded frame queue, and a control disconnect closes both UDP sockets
// immediately even when a frame write is in progress. Pump joins its workers.
func (s *Session) Pump(ctx context.Context, onFrame func(key bool, au []byte) error) error {
	if !s.pumping.CompareAndSwap(false, true) {
		return errors.New("会话已在接收视频")
	}
	if onFrame == nil {
		s.Close()
		return errors.New("未提供视频接收器")
	}
	select {
	case <-s.done:
		return net.ErrClosed
	default:
	}
	life, cancel := context.WithCancelCause(ctx)
	stop := context.AfterFunc(life, s.Close)
	fail := func(err error) {
		if err != nil {
			cancel(err)
			s.Close()
		}
	}
	var workers sync.WaitGroup
	first := make(chan struct{})
	workers.Go(func() { fail(s.drainControl()) })
	workers.Go(func() { fail(s.keepAlive(first)) })
	fail(s.receiveVideo(onFrame, first))
	workers.Wait()
	stop()
	return context.Cause(life)
}

// Restricted hosts send PeerInfo (sometimes more than once), optional bitrate
// updates and Pong. There is no universal message length: do not guess framing
// for unsolicited capabilities (clipboard, terminal, file, display switching).
func (s *Session) drainControl() error {
	for {
		if err := s.ctrl.SetReadDeadline(time.Now().Add(20 * time.Second)); err != nil {
			return net.ErrClosed
		}
		typ, err := proto.ReadType(s.ctrl)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return io.EOF
			}
			if errors.Is(err, net.ErrClosed) {
				return net.ErrClosed
			}
			return errTransport
		}
		switch typ {
		case proto.CtrlPong:
			continue
		case proto.CtrlPeerInfo:
			n, err := proto.ReadType(s.ctrl)
			if err != nil {
				return errTransport
			}
			if n > 8192 {
				return errProtocol
			}
			if _, err := io.CopyN(io.Discard, s.ctrl, int64(n)); err != nil {
				return errTransport
			}
		case proto.CtrlBitrate:
			if _, err := proto.ReadType(s.ctrl); err != nil {
				return errTransport
			}
		default:
			return errProtocol
		}
	}
}

func (s *Session) keepAlive(first <-chan struct{}) error {
	ping := time.NewTicker(5 * time.Second)
	defer ping.Stop()
	retry := time.NewTicker(200 * time.Millisecond)
	defer retry.Stop()
	startup := time.NewTimer(15 * time.Second)
	defer startup.Stop()
	punchTick, firstTimeout := retry.C, startup.C
	for {
		select {
		case <-s.done:
			return nil
		case <-first:
			first, punchTick, firstTimeout = nil, nil, nil
			retry.Stop()
			startup.Stop()
		case <-firstTimeout:
			return errors.New("未收到可解码的视频关键帧，请检查局域网 UDP 连接及编码器")
		case <-punchTick:
			if err := s.punch(); err != nil {
				return err
			}
		case <-ping.C:
			if err := s.send(proto.CtrlPing, nil); err != nil {
				return err
			}
		}
	}
}
