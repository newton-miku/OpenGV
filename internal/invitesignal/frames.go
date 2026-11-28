package invitesignal

import (
	"encoding/binary"
	"io"
	"net"
	"time"

	"golang.org/x/net/websocket"
)

// An eight-entry sliding window. Unlike a refillable burst bucket, this is
// an exact limit on the number of signaling messages in ANY five seconds.
type burstWindow struct {
	times [8]time.Time
	next  int
}

func (w *burstWindow) allow(now time.Time) bool {
	if !w.times[w.next].IsZero() && now.Sub(w.times[w.next]) < 5*time.Second {
		return false
	}
	w.times[w.next] = now
	w.next = (w.next + 1) % len(w.times)
	return true
}

// x/net/websocket handles HTTP upgrade, masking, control replies and JSON
// output, but its Receive returns individual fragments without exposing FIN.
// Observe and validate the RFC 6455 envelope before feeding it to x/net.
// Never deliver part of a fragmented JSON message to the broker. Only the
// reader goroutine touches the gate; it never reads ahead into another frame.
type frameGate struct {
	r                      io.Reader
	header                 [14]byte
	remainingHeader        []byte
	remainingBody          int
	final                  bool
	fragments, size, limit int
	controls               burstWindow
}

func (g *frameGate) start() error {
	h := g.header[:]
	if _, e := io.ReadFull(g.r, h[:2]); e != nil {
		return e
	}
	if h[0]&0x70 != 0 || h[1]&0x80 == 0 {
		return errInvalid
	} // no extensions, clients mask
	fin := h[0]&0x80 != 0
	op := h[0] & 15
	end := 2
	size := uint64(h[1] & 127)
	switch size {
	case 126:
		if _, e := io.ReadFull(g.r, h[2:4]); e != nil {
			return e
		}
		size = uint64(binary.BigEndian.Uint16(h[2:4]))
		end = 4
		if size < 126 {
			return errInvalid
		}
	case 127:
		if _, e := io.ReadFull(g.r, h[2:10]); e != nil {
			return e
		}
		size = binary.BigEndian.Uint64(h[2:10])
		end = 10
		if size <= 65535 {
			return errInvalid
		}
	}
	switch op {
	case websocket.CloseFrame, websocket.PingFrame, websocket.PongFrame:
		if !fin || size > 125 || op == websocket.CloseFrame && size == 1 {
			return errInvalid
		}
		if !g.controls.allow(time.Now()) {
			return errBusy
		}
	case websocket.TextFrame, websocket.ContinuationFrame:
		if (op == websocket.TextFrame) != (g.fragments == 0) {
			return errInvalid
		}
		g.fragments++
		if g.fragments > 256 || size > uint64(g.limit-g.size) {
			return errInvalid
		}
		g.size += int(size)
		if fin {
			g.fragments = 0
			g.size = 0
		}
	default:
		return errInvalid // binary data and unknown opcodes are not signaling
	}
	if _, e := io.ReadFull(g.r, h[end:end+4]); e != nil {
		return e
	}
	g.remainingHeader = h[:end+4]
	g.remainingBody = int(size)
	g.final = fin
	return nil
}
func (g *frameGate) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if len(g.remainingHeader) == 0 && g.remainingBody == 0 {
		if e := g.start(); e != nil {
			return 0, e
		}
	}
	if len(g.remainingHeader) > 0 {
		n := copy(p, g.remainingHeader)
		g.remainingHeader = g.remainingHeader[n:]
		return n, nil
	}
	if len(p) > g.remainingBody {
		p = p[:g.remainingBody]
	}
	n, e := g.r.Read(p)
	g.remainingBody -= n
	return n, e
}
func (g *frameGate) receive(ws *websocket.Conn) ([]byte, error) {
	var message []byte
	for {
		var part []byte
		if err := textCodec.Receive(ws, &part); err != nil {
			return nil, err
		}
		if g.final && len(message) == 0 {
			return part, nil
		}
		message = append(message, part...)
		if g.final {
			return message, nil
		}
	}
}

// x/net also writes pongs from its reader. Give each underlying write a fresh
// deadline so neither idle time nor a blocked reader can stall cleanup.
type timedConn struct{ net.Conn }

func (c timedConn) Write(p []byte) (int, error) {
	if e := c.SetWriteDeadline(time.Now().Add(sendTimeout)); e != nil {
		return 0, e
	}
	return c.Conn.Write(p)
}
