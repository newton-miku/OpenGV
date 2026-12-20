package proto

import (
	"encoding/binary"
	"fmt"
)

const (
	DisplaySwitchRequestSize = 8
	DisplaySwitchResultSize  = 24

	DisplaySwitchApplied  uint32 = 0
	DisplaySwitchRejected uint32 = 1 // the previous stream was left intact
	DisplaySwitchRestored uint32 = 2 // the previous display has a new stream boundary
)

// DisplaySwitchRequest is used only after the host advertises DisplaySwitchV1.
// Index refers to the immutable display list sent during this session's handshake.
type DisplaySwitchRequest struct {
	ID    uint32
	Index uint32
	// Non-zero only for CtrlStreamSize: encoded picture, not display mode.
	Tier uint32
}

func (r DisplaySwitchRequest) Marshal() []byte {
	var b [DisplaySwitchRequestSize]byte
	binary.LittleEndian.PutUint32(b[0:], r.ID)
	binary.LittleEndian.PutUint32(b[4:], r.Index)
	return b[:]
}

func ParseDisplaySwitchRequest(b []byte) (DisplaySwitchRequest, error) {
	if len(b) != DisplaySwitchRequestSize {
		return DisplaySwitchRequest{}, fmt.Errorf("proto: invalid display switch request length")
	}
	r := DisplaySwitchRequest{ID: binary.LittleEndian.Uint32(b[0:]), Index: binary.LittleEndian.Uint32(b[4:])}
	if r.ID == 0 {
		return DisplaySwitchRequest{}, fmt.Errorf("proto: invalid display switch request ID")
	}
	return r, nil
}

// DisplaySwitchResult names the display actually being captured. For Applied
// and Restored, FirstFrame is the next UDP frame ID on that stream (starts at
// an IDR). The host writes the result before sending those UDP frames, but the
// viewer must account for reordering across TCP and UDP.
type DisplaySwitchResult struct {
	ID, Index, Status uint32
	Width, Height     uint32
	FirstFrame        uint16
}

func (r DisplaySwitchResult) Marshal() []byte {
	var b [DisplaySwitchResultSize]byte
	for i, v := range [...]uint32{r.ID, r.Index, r.Status, r.Width, r.Height, uint32(r.FirstFrame)} {
		binary.LittleEndian.PutUint32(b[i*4:], v)
	}
	return b[:]
}

func ParseDisplaySwitchResult(b []byte) (DisplaySwitchResult, error) {
	if len(b) != DisplaySwitchResultSize {
		return DisplaySwitchResult{}, fmt.Errorf("proto: invalid display switch result length")
	}
	word := func(i int) uint32 { return binary.LittleEndian.Uint32(b[i*4:]) }
	r := DisplaySwitchResult{
		ID: word(0), Index: word(1), Status: word(2), Width: word(3), Height: word(4),
		FirstFrame: uint16(word(5)),
	}
	if r.ID == 0 || r.Status > DisplaySwitchRestored || word(5) > 0xffff {
		return DisplaySwitchResult{}, fmt.Errorf("proto: invalid display switch result fields")
	}
	if r.Status != DisplaySwitchRejected && !ValidNV12Dimensions(r.Width, r.Height) {
		return DisplaySwitchResult{}, fmt.Errorf("proto: invalid display switch dimensions")
	}
	return r, nil
}

// ValidNV12Dimensions bounds the decoder layout before allocating any buffers.
func ValidNV12Dimensions(w, h uint32) bool {
	return w > 0 && h > 0 && w <= 8192 && h <= 8192 && w%2 == 0 && h%2 == 0 && w*h <= 8192*4320
}

// HasAnnexBIDR recognizes the first H.264 VCL NAL, after any parameter sets.
func HasAnnexBIDR(au []byte) bool {
	for i := 0; i+3 < len(au); i++ {
		if au[i] == 0 && au[i+1] == 0 && au[i+2] == 1 {
			if typ := au[i+3] & 31; typ >= 1 && typ <= 5 {
				return typ == 5
			}
		}
	}
	return false
}
