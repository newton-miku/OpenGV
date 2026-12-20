package proto

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

// AppWindowsV1 is opt-in on a LAN control session. Public control requires
// AppWindowPartsV1 and local approval; replies there are split into bounded
// parts. No native handle or PID crosses the wire.
const (
	CtrlAppWindowRequest  = 60
	CtrlAppWindowList     = 61
	CtrlAppWindowFrame    = 62
	MaxAppWindows         = 3
	MaxAppWindowEdge      = 1440
	MaxAppWindowFrame     = 768 << 10
	MaxAppWindowList      = 512 << 10
	windowHeaderSize      = 13
	windowInputSize       = windowHeaderSize + 4 + 20
	MaxAppWindowTextBytes = 1024
	MaxAppWindowRequest   = windowHeaderSize + MaxAppWindowTextBytes
	maxNativeInfo         = 8 << 10
	MaxAppWindowJPEG      = MaxAppWindowFrame - windowHeaderSize - 2 - maxNativeInfo
	AppIconEdge           = 32
)

const (
	WindowList byte = iota + 1
	WindowPull
	WindowClose
	WindowBlur
	WindowInput
	WindowPullNative // opt-in via the catalog; optional requested logical size
	WindowText       // a single local IME commit, only after TextInput is advertised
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
	// On WindowUnavailable only, the otherwise unused input-blocked bit
	// distinguishes OS capture denial. Older peers keep their generic error.
	CaptureDeniedV1 bool        `json:"captureDeniedV1,omitempty"`
	TextInput       bool        `json:"textInput,omitempty"`
	Native          bool        `json:"native,omitempty"`
	Denied          bool        `json:"denied,omitempty"`
	Windows         []AppWindow `json:"windows,omitempty"`
}

func ParseAppWindowList(b []byte) (AppWindowList, error) {
	var l AppWindowList
	if len(b) > MaxAppWindowList || !utf8.Valid(b) || json.Unmarshal(b, &l) != nil || len(l.Windows) > 256 || (l.Denied && (l.TextInput || l.Native || l.CaptureDeniedV1 || len(l.Windows) > 0)) {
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

// ValidAppWindowText accepts one bounded, single-line commit. Do not split a
// commit across requests: the focused window may change between them. Enter,
// Tab, Backspace and other controls must take the ordinary key path.
func ValidAppWindowText(text string) bool {
	if len(text) == 0 || len(text) > MaxAppWindowTextBytes || !utf8.ValidString(text) {
		return false
	}
	for _, r := range text {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return false
		}
	}
	return true
}

type AppWindowRequest struct {
	WindowStream
	Op            byte
	X, Y          uint16 // pointer at the time of the event, normalized against the image
	Event         InputEvent
	Text          string // WindowText only, never composition or clipboard data
	Width, Height uint16 // DIPs; both zero unless a user resized this proxy
}

func (q AppWindowRequest) Marshal() []byte {
	b := q.header(q.Op)
	if q.Op == WindowPullNative {
		b = binary.LittleEndian.AppendUint16(b, q.Width)
		b = binary.LittleEndian.AppendUint16(b, q.Height)
	} else if q.Op == WindowInput {
		b = binary.LittleEndian.AppendUint16(b, q.X)
		b = binary.LittleEndian.AppendUint16(b, q.Y)
		b = append(b, q.Event.Marshal()...)
	} else if q.Op == WindowText {
		b = append(b, q.Text...)
	}
	return b
}

func ParseAppWindowRequest(b []byte) (AppWindowRequest, error) {
	if len(b) < windowHeaderSize || len(b) > MaxAppWindowRequest {
		return AppWindowRequest{}, errWindow
	}
	q := AppWindowRequest{WindowStream: windowStream(b), Op: b[12]}
	if q.Op == WindowList {
		if len(b) != windowHeaderSize || q.WindowStream != (WindowStream{}) {
			return AppWindowRequest{}, errWindow
		}
		return q, nil
	}
	if q.Op < WindowPull || q.Op > WindowText || q.ID == 0 || q.Stream == 0 {
		return AppWindowRequest{}, errWindow
	}
	if q.Op == WindowPullNative {
		if len(b) != windowHeaderSize+4 {
			return AppWindowRequest{}, errWindow
		}
		q.Width = binary.LittleEndian.Uint16(b[13:])
		q.Height = binary.LittleEndian.Uint16(b[15:])
		if (q.Width != 0 || q.Height != 0) && (q.Width < 160 || q.Height < 100 || q.Width > 8192 || q.Height > 8192) {
			return AppWindowRequest{}, errWindow
		}
	} else if q.Op == WindowInput {
		if len(b) != windowInputSize {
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
	} else if q.Op == WindowText {
		q.Text = string(b[windowHeaderSize:])
		if !ValidAppWindowText(q.Text) {
			return AppWindowRequest{}, errWindow
		}
	} else if len(b) != windowHeaderSize {
		return AppWindowRequest{}, errWindow
	}
	return q, nil
}

// Only standard cursor shapes can be selected, never images or OS handles.
// Their order matches the Win32 system cursor table in window_capture_windows.cc.
const (
	AppCursorArrow byte = iota
	AppCursorText
	AppCursorPointer
	AppCursorMove
	AppCursorEW
	AppCursorNS
	AppCursorNWSE
	AppCursorNESW
	AppCursorNotAllowed
	AppCursorCrosshair
	AppCursorWait
	AppCursorProgress
	AppCursorHelp
)

// WindowHints are relative to the captured source, not the host desktop.
// An absent system caret is encoded as an all-zero rectangle.
type WindowHints struct {
	Cursor byte `json:"cursor,omitempty"`
	CaretX int  `json:"cx,omitempty"`
	CaretY int  `json:"cy,omitempty"`
	CaretH int  `json:"ch,omitempty"`
}

// NativeWindowInfo describes the actual capture, not the downscaled JPEG.
// Only open windows have metadata. Fixed-size RGBA avoids decoding arbitrary
// icon files from a peer; no executable path, PID or HWND leaves the host.
type NativeWindowInfo struct {
	WindowHints
	Width     int    `json:"w"`
	Height    int    `json:"h"`
	DPI       int    `json:"dpi"`
	Resizable bool   `json:"resize,omitempty"`
	Title     string `json:"title,omitempty"`
	Icon      []byte `json:"icon,omitempty"`
}

func (n *NativeWindowInfo) valid() bool {
	caret := n.CaretX == 0 && n.CaretY == 0 && n.CaretH == 0 ||
		n.CaretX >= 0 && n.CaretX < n.Width && n.CaretY >= 0 && n.CaretH > 0 && n.CaretH <= n.Height && n.CaretY <= n.Height-n.CaretH
	return caret && n.Cursor <= AppCursorHelp && n.Width > 0 && n.Width <= 32768 && n.Height > 0 && n.Height <= 32768 && n.DPI >= 48 && n.DPI <= 960 &&
		len(n.Title) <= 1024 && (len(n.Icon) == 0 || len(n.Icon) == AppIconEdge*AppIconEdge*4)
}

type AppWindowFrame struct {
	WindowStream
	Status       byte
	InputBlocked bool
	JPEG         []byte
	Native       *NativeWindowInfo
}

func (f AppWindowFrame) Marshal() []byte {
	code := f.Status
	if f.InputBlocked {
		code |= 128
	}
	if f.Native != nil {
		info, err := json.Marshal(f.Native)
		if err != nil || len(info) > maxNativeInfo {
			return nil
		}
		b := binary.LittleEndian.AppendUint16(f.header(code|64), uint16(len(info)))
		return append(append(b, info...), f.JPEG...)
	}
	return append(f.header(code), f.JPEG...)
}

func ParseAppWindowFrame(b []byte) (AppWindowFrame, error) {
	if len(b) < windowHeaderSize || len(b) > MaxAppWindowFrame {
		return AppWindowFrame{}, errWindow
	}
	f := AppWindowFrame{WindowStream: windowStream(b), Status: b[12] & 63, InputBlocked: b[12]&128 != 0}
	payload := b[windowHeaderSize:]
	if b[12]&64 != 0 {
		if len(payload) < 2 || (f.Status != WindowImage && f.Status != WindowIdle) {
			return AppWindowFrame{}, errWindow
		}
		n := int(binary.LittleEndian.Uint16(payload))
		payload = payload[2:]
		if n > maxNativeInfo || n > len(payload) {
			return AppWindowFrame{}, errWindow
		}
		var info NativeWindowInfo
		if !utf8.Valid(payload[:n]) || json.Unmarshal(payload[:n], &info) != nil || !info.valid() {
			return AppWindowFrame{}, errWindow
		}
		f.Native, payload = &info, payload[n:]
	}
	f.JPEG = payload
	if f.ID == 0 || f.Stream == 0 || f.Status < WindowImage || f.Status > WindowResizing || (f.Status == WindowImage) != (len(f.JPEG) > 0) {
		return AppWindowFrame{}, errWindow
	}
	return f, nil
}
