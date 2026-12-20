package proto

import (
	"encoding/binary"
	"errors"
)

// TerminalMuxV1 rides the existing reliable tool channel and its outer Blob.
// IDs are strictly increasing per admitted connection, never OS handles or PIDs.
const (
	CtrlTerminalMux   = 67
	MaxTerminals      = 4
	MaxTerminalPacket = 8192
	MaxTerminalInput  = 4096
	TerminalHeader    = 5
	TerminalMinCols   = 20
	TerminalMaxCols   = 320
	TerminalMinRows   = 5
	TerminalMaxRows   = 120
)
const (
	TerminalCreate byte = iota + 1
	TerminalWrite
	TerminalResize
	TerminalEnd
	TerminalStarted
	TerminalData
	TerminalResized
	TerminalExited
	TerminalDenied
	TerminalLimit
	TerminalUnavailable
	TerminalBusy
)

type TerminalPacket struct {
	ID   uint32
	Op   byte
	Data []byte
}

func TerminalGeometry(cols, rows int) []byte {
	b := make([]byte, 4)
	binary.LittleEndian.PutUint16(b, uint16(clampTerminal(cols, TerminalMinCols, TerminalMaxCols)))
	binary.LittleEndian.PutUint16(b[2:], uint16(clampTerminal(rows, TerminalMinRows, TerminalMaxRows)))
	return b
}
func clampTerminal(v, low, high int) int { return min(high, max(v, low)) }

func (t TerminalPacket) Size() (int, int) {
	if len(t.Data) != 4 {
		return 0, 0
	}
	return int(binary.LittleEndian.Uint16(t.Data)), int(binary.LittleEndian.Uint16(t.Data[2:]))
}
func (t TerminalPacket) Marshal() []byte {
	b := make([]byte, TerminalHeader+len(t.Data))
	binary.LittleEndian.PutUint32(b, t.ID)
	b[4] = t.Op
	copy(b[5:], t.Data)
	return b
}
func ParseTerminalPacket(b []byte, fromController bool) (TerminalPacket, error) {
	if len(b) >= TerminalHeader && len(b) <= MaxTerminalPacket {
		t := TerminalPacket{binary.LittleEndian.Uint32(b), b[4], b[5:]}
		if t.ID != 0 && fromController == (t.Op >= TerminalCreate && t.Op <= TerminalEnd) {
			switch t.Op {
			case TerminalCreate, TerminalResize, TerminalStarted, TerminalResized:
				c, r := t.Size()
				if c >= TerminalMinCols && c <= TerminalMaxCols && r >= TerminalMinRows && r <= TerminalMaxRows {
					return t, nil
				}
			case TerminalWrite, TerminalData:
				if len(t.Data) > 0 && (t.Op == TerminalData || len(t.Data) <= MaxTerminalInput) {
					return t, nil
				}
			case TerminalEnd, TerminalExited, TerminalDenied, TerminalLimit, TerminalUnavailable, TerminalBusy:
				if len(t.Data) == 0 {
					return t, nil
				}
			}
		}
	}
	return TerminalPacket{}, errors.New("无效的终端会话消息")
}
