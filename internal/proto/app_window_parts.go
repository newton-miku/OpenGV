package proto

import "encoding/binary"

// ICE uses a reliable, ordered channel. Bound each write independently, and
// never raise the transport's limit for unrelated messages. One host writer
// serializes replies; pongs and other controls may interleave between parts.
const (
	CtrlAppWindowPart = 65
	appPartHeader     = 12
	appPartBytes      = 8192 - appPartHeader
)

func appReplyLimit(typ uint32) int {
	switch typ {
	case CtrlAppWindowList:
		return MaxAppWindowList
	case CtrlAppWindowFrame:
		return MaxAppWindowFrame
	}
	return 0
}

func WriteAppWindowParts(typ uint32, data []byte, send func([]byte) error) error {
	if len(data) == 0 || len(data) > appReplyLimit(typ) {
		return errWindow
	}
	for i := 0; i < len(data); i += appPartBytes {
		chunk := data[i:min(i+appPartBytes, len(data))]
		b := make([]byte, appPartHeader+len(chunk))
		binary.LittleEndian.PutUint32(b, typ)
		binary.LittleEndian.PutUint32(b[4:], uint32(len(data)))
		binary.LittleEndian.PutUint32(b[8:], uint32(i))
		copy(b[appPartHeader:], chunk)
		if err := send(b); err != nil {
			return err
		}
	}
	return nil
}

func ValidAppWindowPart(b []byte) bool {
	if len(b) <= appPartHeader || len(b) > 8192 {
		return false
	}
	typ, total, at := binary.LittleEndian.Uint32(b), binary.LittleEndian.Uint32(b[4:]), binary.LittleEndian.Uint32(b[8:])
	return total <= uint32(appReplyLimit(typ)) && at < total && at%appPartBytes == 0 && uint32(len(b)-appPartHeader) == min(appPartBytes, total-at)
}

// AppWindowAssembler accepts exactly one contiguous bounded response. A
// partially received image is never decoded and dies with this connection.
type AppWindowAssembler struct {
	typ uint32
	buf []byte
}

func (a *AppWindowAssembler) Push(b []byte) (uint32, []byte, error) {
	if !ValidAppWindowPart(b) {
		*a = AppWindowAssembler{}
		return 0, nil, errWindow
	}
	typ, total, at := binary.LittleEndian.Uint32(b), int(binary.LittleEndian.Uint32(b[4:])), int(binary.LittleEndian.Uint32(b[8:]))
	// Do not let a later tail complete a reply across a rejected fragment.
	if at != len(a.buf) || at != 0 && (a.typ != typ || cap(a.buf) != total) {
		*a = AppWindowAssembler{}
		return 0, nil, errWindow
	}
	if at == 0 {
		a.typ, a.buf = typ, make([]byte, 0, total)
	}
	a.buf = append(a.buf, b[appPartHeader:]...)
	if len(a.buf) < total {
		return 0, nil, nil
	}
	data := a.buf
	*a = AppWindowAssembler{}
	return typ, data, nil
}
