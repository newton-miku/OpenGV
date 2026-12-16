package desktopcore

import (
	"bytes"
	"encoding/binary"
	"math/bits"
)

const (
	maxAVCNALs      = 256
	maxAVCParam     = 4096 // at most 32 SPS and 256 PPS entries
	avcSliceProbe   = 33   // NAL header plus at most 32 slice bytes
	maxAVCDimension = 8192
)

// AVCFrame owns a complete Annex-B AU. IDRs also carry both matching Annex-B CSD units.
type AVCFrame struct {
	Data, SPS, PPS []byte
	Width, Height  int
	Key            bool
}

type avcSPS struct {
	raw           []byte
	width, height int
}
type avcPPS struct {
	raw []byte
	sps int
}

// AVCGate is used serially, one zero value per decoder generation.
type AVCGate struct {
	sps       [32]avcSPS
	pps       [256]avcPPS
	active    bool
	activePPS int
}

// Lost retains this generation's parameter sets but closes the gate until an IDR.
func (g *AVCGate) Lost() { g.active = false }

func (g *AVCGate) reject() (*AVCFrame, bool) { g.Lost(); return nil, true }

// Feed accepts one complete AU; the second result indicates an IDR is needed.
// This checks decoder configuration and slice references, not coded picture data.
func (g *AVCGate) Feed(au []byte) (*AVCFrame, bool) {
	if len(au) > maxPendingBytes {
		return g.reject()
	}
	prefix := []byte{0, 0, 1}
	i := bytes.Index(au, prefix)
	if i < 0 || len(bytes.Trim(au[:i], "\x00")) != 0 {
		return g.reject()
	}
	remaining := au[i+len(prefix):]
	selected, key := -1, false
	for count := 0; ; count++ {
		if count == maxAVCNALs {
			return g.reject()
		}
		n, rest := splitNAL(remaining, prefix)
		if len(n) < 2 || n[0]&0x80 != 0 {
			return g.reject()
		}
		kind := n[0] & 31
		switch kind {
		case 7, 8:
			if selected >= 0 || len(n) > maxAVCParam || n[0]&0x60 == 0 || !g.storeParameter(kind, n) {
				// A rejected redefinition must not leave an older entry with the same ID usable.
				*g = AVCGate{}
				return nil, true
			}
		case 1, 5:
			// Only the short slice header prefix is needed. Do not copy the coded picture.
			r := avcReader(n[1:min(len(n), avcSliceProbe)])
			firstMB, slice, p := r.slicePrefix()
			idr := kind == 5
			if r.bad || (idr && (n[0]&0x60 == 0 || slice%5 != 2 && slice%5 != 4)) {
				return g.reject()
			}
			if selected < 0 {
				if firstMB != 0 {
					return g.reject()
				}
				selected, key = p, idr
			} else if firstMB == 0 || p != selected || key != idr {
				return g.reject()
			}
		case 6, 9, 10, 11, 12: // SEI, delimiter, end and filler NALs have no parameter references.
		default:
			return g.reject() // Data partitions, extensions and reserved types are unsupported.
		}
		if rest == nil {
			break
		}
		remaining = rest
	}
	if selected < 0 {
		return nil, !g.active
	}
	p := g.pps[selected]
	s := g.sps[p.sps]
	if p.raw == nil || s.raw == nil || !key && (!g.active || selected != g.activePPS) {
		return g.reject()
	}
	f := &AVCFrame{Data: bytes.Clone(au), Width: s.width, Height: s.height, Key: key}
	if key {
		f.SPS, f.PPS = avcCSD(s.raw), avcCSD(p.raw)
		g.active, g.activePPS = true, selected
	}
	return f, false
}

func avcCSD(n []byte) []byte { return append([]byte{0, 0, 0, 1}, n...) }

func (g *AVCGate) storeParameter(kind byte, n []byte) bool {
	r := avcReader(n[1:])
	if kind == 7 {
		id, width, height := avcDimensions(&r)
		if r.bad {
			return false
		}
		if !bytes.Equal(n, g.sps[id].raw) {
			if g.active && g.pps[g.activePPS].sps == id {
				g.Lost()
			}
			g.sps[id] = avcSPS{bytes.Clone(n), width, height}
		}
	} else {
		id, s := r.ue(255), r.ue(31)
		r.bits(2) // entropy coding and bottom-field order flags
		r.ue(0)   // Slice groups (FMO) are not supported.
		r.ue(31)
		r.ue(31)
		r.bits(3) // default ref counts, weighted prediction
		r.ue(1023)
		r.ue(1023)
		r.ue(24)  // signed QP and chroma offsets as code numbers
		r.bits(3) // deblocking, constrained intra prediction, redundant picture flags
		if r.bad {
			return false
		}
		if !bytes.Equal(n, g.pps[id].raw) {
			if g.active && id == g.activePPS {
				g.Lost()
			}
			g.pps[id] = avcPPS{bytes.Clone(n), s}
		}
	}
	return true
}

// avcReader removes emulation prevention from bounded configuration/header bytes.
type avcBits struct {
	data []byte
	pos  int
	bad  bool
}

func avcReader(src []byte) avcBits {
	dst := make([]byte, 0, len(src))
	zeros := 0
	for i, b := range src {
		if zeros == 2 && b == 3 {
			if i+1 == len(src) {
				break
			}
			if src[i+1] > 3 {
				return avcBits{bad: true}
			}
			zeros = 0
			continue
		}
		dst = append(dst, b)
		if b == 0 {
			zeros++
		} else {
			zeros = 0
		}
	}
	return avcBits{data: dst}
}
func (r *avcBits) bits(n int) int {
	if r.bad || r.pos+n > len(r.data)*8 {
		r.bad = true
		return 0
	}
	v := 0
	for range n {
		v = v<<1 | int((r.data[r.pos/8]>>(7-r.pos%8))&1)
		r.pos++
	}
	return v
}
func (r *avcBits) ue(maximum int) int {
	z := 0
	for !r.bad && r.bits(1) == 0 {
		z++
		if z > 20 {
			r.bad = true
		}
	}
	v := (1 << z) - 1 + r.bits(z)
	if r.bad || v > maximum {
		r.bad = true
		return 0
	}
	return v
}

func (r *avcBits) slicePrefix() (firstMB, sliceType, pps int) {
	return r.ue(262143), r.ue(9), r.ue(255)
}

// Parse the SPS prefix through frame cropping, bounding coded dimensions before crop arithmetic.
func avcDimensions(r *avcBits) (id, width, height int) {
	profile := r.bits(8)
	r.bits(16)
	id = r.ue(31)
	chroma := 1
	switch profile {
	case 66, 77, 88: // baseline, main, extended
	case 100, 110, 122, 244: // high profiles without custom scaling matrices
		chroma = r.ue(3)
		if chroma == 3 && r.bits(1) != 0 {
			chroma = 0
		}
		r.ue(6)
		r.ue(6)
		r.bits(1)
		if r.bits(1) != 0 {
			r.bad = true
		}
	default:
		r.bad = true
	}
	r.ue(12) // log2_max_frame_num_minus4
	switch r.ue(2) {
	case 0:
		r.ue(12)
	case 1:
		r.bits(1)
		r.ue(1 << 20)
		r.ue(1 << 20)
		for count := r.ue(255); count > 0; count-- {
			r.ue(1 << 20)
		}
	}
	r.ue(16)
	r.bits(1) // reference frames and gaps flag
	width = (r.ue(maxAVCDimension/16-1) + 1) * 16
	height = (r.ue(maxAVCDimension/16-1) + 1) * 16
	frameFactor := 2 - r.bits(1)
	height *= frameFactor
	if height > maxAVCDimension || width*height > 4096*4096 {
		r.bad = true
	}
	if frameFactor == 2 {
		r.bits(1)
	}
	r.bits(1) // MBAFF and direct inference flags
	if r.bits(1) != 0 {
		x, y := 1, frameFactor
		if chroma == 1 || chroma == 2 {
			x = 2
		}
		if chroma == 1 {
			y *= 2
		}
		width -= x * (r.ue(maxAVCDimension) + r.ue(maxAVCDimension))
		height -= y * (r.ue(maxAVCDimension) + r.ue(maxAVCDimension))
	}
	r.bits(1) // vui_parameters_present_flag; decoder interprets the VUI itself.
	if width < 2 || height < 2 {
		r.bad = true
	}
	return
}

// splitNAL starts immediately after a start code. A final, empty NAL is
// distinguishable from end-of-stream by the non-nil zero-length rest.
func splitNAL(data, prefix []byte) (nal, rest []byte) {
	if i := bytes.Index(data, prefix); i >= 0 {
		rest = data[i+len(prefix):]
		data = data[:i]
	}
	return bytes.TrimRight(data, "\x00"), rest
}

// AVCReadbackPPS returns the one PPS ID of a pure P access unit or -1.
// The caller also checks sequence adjacency. This is not a decoder gate:
// without the active SPS we cannot determine the full frame_num.
func AVCReadbackPPS(au []byte) int {
	prefix := []byte{0, 0, 1}
	if len(au) > maxPendingBytes {
		return -1
	}
	if bytes.HasPrefix(au, []byte{0, 0, 0, 1}) {
		au = au[1:]
	}
	if !bytes.HasPrefix(au, prefix) {
		return -1
	}
	remaining := au[len(prefix):]
	previous, selected := -1, -1
	var framePrefix int
	var reference bool
	for count := 0; remaining != nil; count++ {
		if count >= maxAVCNALs {
			return -1
		}
		n, rest := splitNAL(remaining, prefix)
		remaining = rest
		if len(n) < 2 || n[0]&0x80 != 0 {
			return -1
		}
		if count == 0 && n[0] == 9 && len(n) == 2 {
			switch n[1] {
			case 0x30, 0x50, 0xd0, 0xf0: // primary_pic_type permits P, then rbsp_trailing_bits
				continue
			}
		}
		if n[0]&31 != 1 {
			return -1
		}
		r := avcReader(n[1:min(len(n), avcSliceProbe)])
		mb, slice, p := r.slicePrefix()
		frame := r.bits(4) // Minimum frame_num width for the supported SPS profiles.
		if r.bad || slice != 0 && slice != 5 {
			return -1
		}

		ref := n[0]&0x60 != 0
		if len(n) <= avcSliceProbe && !r.hasPTail(ref) {
			return -1
		}

		if selected < 0 {
			if mb != 0 {
				return -1
			}
			selected, framePrefix, reference = p, frame, ref
		} else if mb <= previous || p != selected || frame != framePrefix || ref != reference {
			return -1
		}
		previous = mb
	}
	return selected
}

// For slices that fit in the probe, check the minimum space after the first
// four frame_num bits. Alignment and escaped CABAC zero words are not data.
func (r *avcBits) hasPTail(ref bool) bool {
	rbsp := bytes.TrimRight(r.data, "\x00")
	if len(rbsp) == 0 {
		return false
	}
	stop := len(rbsp)*8 - 1 - bits.TrailingZeros8(rbsp[len(rbsp)-1])
	// Two reference-list flags, slice_qp_delta and a one-MB CAVLC skip
	// run (ue(1)). CABAC needs more space.
	minTail := 2 + 1 + 3
	if ref {
		minTail++ // adaptive_ref_pic_marking_mode_flag
	}
	return stop-r.pos >= minTail
}

// LengthPrefixedAVC repacks one gate-validated Annex-B access unit for a
// four-byte-length decoder. Supply the selected parameter sets separately.
// It never modifies or retains the source, including on malformed input.
func LengthPrefixedAVC(au []byte) []byte {
	if len(au) > maxPendingBytes {
		return nil
	}
	prefix := []byte{0, 0, 1}
	i := bytes.Index(au, prefix)
	if i < 0 || len(bytes.Trim(au[:i], "\x00")) != 0 {
		return nil
	}
	remaining := au[i+3:]
	sample := make([]byte, 0, len(au)+maxAVCNALs)
	picture := false
	for count := 0; remaining != nil; count++ {
		if count >= maxAVCNALs {
			return nil
		}
		n, rest := splitNAL(remaining, prefix)
		remaining = rest
		if len(n) < 2 || n[0]&0x80 != 0 {
			return nil
		}
		switch n[0] & 31 {
		case 7, 8:
			continue
		case 1, 5:
			picture = true
		case 6, 9, 10, 11, 12:
		default:
			return nil
		}
		sample = binary.BigEndian.AppendUint32(sample, uint32(len(n)))
		sample = append(sample, n...)
	}
	if !picture {
		return nil
	}
	return sample
}
