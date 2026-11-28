package webnative

import (
	"bytes"
	"encoding/binary"
)

const maxConfigBytes = 64 << 10

var startCode = []byte{0, 0, 0, 1}
var shortStart = []byte{0, 0, 1}

// The current stream's parameter sets, stored in Annex B form. An MF host
// can send an AVCDecoderConfigurationRecord; hardware encoders can instead
// supply SPS/PPS in-band. Never carry this cache to a different Session.
type parameterSets struct{ sps, pps []byte }

// walkNALs accepts both start-code lengths and leading/trailing zero bytes.
// Reject empty or invalid NAL headers. Do not build a list proportional to
// the number of NALs in a (possibly hostile) access unit.
func walkNALs(au []byte, visit func(byte, []byte) bool) bool {
	p := bytes.Index(au, shortStart)
	if p < 0 || len(bytes.Trim(au[:p], "\x00")) != 0 {
		return false
	}
	for {
		au = au[p+len(shortStart):]
		p = bytes.Index(au, shortStart)
		unit := au
		if p >= 0 {
			unit = au[:p]
		}
		unit = bytes.TrimRight(unit, "\x00")
		if len(unit) < 2 || unit[0]&0x80 != 0 {
			return false
		}
		typ := unit[0] & 31
		if typ == 0 || typ >= 24 || !visit(typ, unit) {
			return false
		}
		if p == -1 {
			return true
		}
	}
}

func (p *parameterSets) add(typ byte, nal []byte) bool {
	var part *[]byte
	switch typ {
	case 7:
		part = &p.sps
	case 8:
		part = &p.pps
	default:
		return true
	}
	if len(p.sps)+len(p.pps)+len(startCode)+len(nal) > maxConfigBytes {
		return false
	}
	*part = append(*part, startCode...)
	*part = append(*part, nal...)
	return true
}

func (p *parameterSets) configure(config []byte) bool {
	if len(config) == 0 {
		return true
	}
	if len(config) > maxConfigBytes {
		return false
	}
	var sets parameterSets
	if config[0] == 1 {
		// AVCDecoderConfigurationRecord: the SPS and PPS use big-endian lengths.
		if len(config) < 7 || config[4]&0xfc != 0xfc || config[5]&0xe0 != 0xe0 {
			return false
		}
		count := int(config[5] & 31)
		data := config[6:]
		for _, typ := range []byte{7, 8} {
			if typ == 8 {
				if len(data) == 0 {
					return false
				}
				count, data = int(data[0]), data[1:]
			}
			for range count {
				if len(data) < 2 {
					return false
				}
				n := int(binary.BigEndian.Uint16(data))
				data = data[2:]
				if n < 2 || n > len(data) || data[0]&0x80 != 0 || data[0]&31 != typ || !sets.add(typ, data[:n]) {
					return false
				}
				data = data[n:]
			}
		}
		// High-profile avcC can have an extension here; it is not video payload.
	} else if !walkNALs(config, sets.add) {
		return false
	}
	*p = sets
	return true
}

// prepare is called only after sequence-order validation. A late or malformed
// AU must not replace the active configuration. Never mark an inter picture
// as key and never forward an IDR without both parameter sets before its VCL.
func (p *parameterSets) prepare(au []byte) (frame []byte, key bool, valid bool) {
	var in parameterSets
	var vcl byte
	ok := walkNALs(au, func(typ byte, nal []byte) bool {
		if typ == 7 || typ == 8 {
			return vcl == 0 && in.add(typ, nal)
		}
		if typ >= 1 && typ <= 5 {
			if vcl == 0 {
				vcl = typ
			} else if (vcl == 5) != (typ == 5) {
				return false
			}
		}
		return true
	})
	if !ok {
		return nil, false, false
	}
	updated := *p
	if len(in.sps) > 0 {
		updated.sps = in.sps
	}
	if len(in.pps) > 0 {
		updated.pps = in.pps
	}
	if len(updated.sps)+len(updated.pps) > maxConfigBytes {
		return nil, false, false
	}
	*p = updated
	if vcl == 0 {
		return nil, false, true
	} // configuration-only AU
	if vcl != 5 {
		return au, false, true
	}
	if len(p.sps) == 0 || len(p.pps) == 0 {
		return nil, false, false
	}
	if len(in.sps) > 0 && len(in.pps) > 0 {
		return au, true, true
	}
	frame = make([]byte, 0, len(p.sps)+len(p.pps)+len(au))
	frame = append(frame, p.sps...)
	frame = append(frame, p.pps...)
	return append(frame, au...), true, true
}
