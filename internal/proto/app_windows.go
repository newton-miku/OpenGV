package proto

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"
)

// AppWindowsV1 is opt-in on both ends of a LAN control session. All three
// messages use the normal blob prefix. No native handle or PID crosses the wire.
const (
	CtrlAppWindowRequest = 60
	CtrlAppWindowList    = 61
	CtrlAppWindowFrame   = 62
	MaxAppWindows        = 3
	MaxAppWindowEdge     = 1440
	MaxAppWindowFrame    = 768 << 10
	MaxAppWindowList     = 512 << 10
	windowHeaderSize     = 13
	MaxAppWindowRequest  = windowHeaderSize + 4 + 20
	MaxAppWindowJPEG     = MaxAppWindowFrame - windowHeaderSize
)

const (
	WindowList byte = iota + 1
	WindowPull
	WindowClose
	WindowBlur
	WindowInput
)

const (
	WindowImage byte = iota + 1
	WindowIdle
	WindowMinimized
	WindowGone
	WindowUnavailable
	WindowBusy
	WindowResizing
)

var errWindow = errors.New("无效的独立窗口消息")

type AppWindow struct {
	ID        uint64 `json:"id"`
	Title     string `json:"title"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	Minimized bool   `json:"minimized,omitempty"`
}

type AppWindowList struct {
	Denied  bool        `json:"denied,omitempty"`
	Windows []AppWindow `json:"windows,omitempty"`
}

func ParseAppWindowList(b []byte) (AppWindowList, error) {
	var l AppWindowList
	if len(b) > MaxAppWindowList || !utf8.Valid(b) || json.Unmarshal(b, &l) != nil || len(l.Windows) > 256 || (l.Denied && len(l.Windows) > 0) {
		return AppWindowList{}, errWindow
	}
	seen := map[uint64]bool{}
	for _, w := range l.Windows {
		if w.ID == 0 || seen[w.ID] || strings.TrimSpace(w.Title) == "" || len(w.Title) > 1024 || w.Width < 1 || w.Width > 32768 || w.Height < 1 || w.Height > 32768 {
			return AppWindowList{}, errWindow
		}
		seen[w.ID] = true
	}
	return l, nil
}

// Stream is a viewer-local generation, not an authorization token. Late frames
// and key releases from a previously closed proxy cannot affect a new one.
type WindowStream struct {
	ID     uint64
	Stream uint32
}

func (s WindowStream) header(code byte) []byte {
	b := make([]byte, windowHeaderSize)
	binary.LittleEndian.PutUint64(b, s.ID)
	binary.LittleEndian.PutUint32(b[8:], s.Stream)
	b[12] = code
	return b
}

func windowStream(b []byte) WindowStream {
	return WindowStream{binary.LittleEndian.Uint64(b), binary.LittleEndian.Uint32(b[8:])}
}

type AppWindowRequest struct {
	WindowStream
	Op    byte
	X, Y  uint16 // pointer at the time of the event, normalized against the image
	Event InputEvent
}

func (q AppWindowRequest) Marshal() []byte {
	b := q.header(q.Op)
	if q.Op == WindowInput {
		b = binary.LittleEndian.AppendUint16(b, q.X)
		b = binary.LittleEndian.AppendUint16(b, q.Y)
		b = append(b, q.Event.Marshal()...)
	}
	return b
}

func ParseAppWindowRequest(b []byte) (AppWindowRequest, error) {
	if len(b) < windowHeaderSize {
		return AppWindowRequest{}, errWindow
	}
	q := AppWindowRequest{WindowStream: windowStream(b), Op: b[12]}
	if q.Op == WindowList {
		if len(b) != windowHeaderSize || q.WindowStream != (WindowStream{}) {
			return AppWindowRequest{}, errWindow
		}
		return q, nil
	}
	if q.Op < WindowPull || q.Op > WindowInput || q.ID == 0 || q.Stream == 0 {
		return AppWindowRequest{}, errWindow
	}
	if q.Op == WindowInput {
		if len(b) != MaxAppWindowRequest {
			return AppWindowRequest{}, errWindow
		}
		q.X = binary.LittleEndian.Uint16(b[13:])
		q.Y = binary.LittleEndian.Uint16(b[15:])
		q.Event, _ = ParseInputEvent(b[17:])
		switch q.Event.Type {
		case InKey, InMouseAbs, InMouseBtn, InMouseWheel:
		default:
			return AppWindowRequest{}, errWindow
		}
	} else if len(b) != windowHeaderSize {
		return AppWindowRequest{}, errWindow
	}
	return q, nil
}

type AppWindowFrame struct {
	WindowStream
	Status       byte
	InputBlocked bool
	JPEG         []byte
}

func (f AppWindowFrame) Marshal() []byte {
	code := f.Status
	if f.InputBlocked {
		code |= 128
	}
	return append(f.header(code), f.JPEG...)
}

func ParseAppWindowFrame(b []byte) (AppWindowFrame, error) {
	if len(b) < windowHeaderSize || len(b) > MaxAppWindowFrame {
		return AppWindowFrame{}, errWindow
	}
	f := AppWindowFrame{WindowStream: windowStream(b), Status: b[12] & 127, InputBlocked: b[12]&128 != 0, JPEG: b[windowHeaderSize:]}
	if f.ID == 0 || f.Stream == 0 || f.Status < WindowImage || f.Status > WindowResizing || (f.Status == WindowImage) != (len(f.JPEG) > 0) {
		return AppWindowFrame{}, errWindow
	}
	return f, nil
}
