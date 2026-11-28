// Package codec 提供 OpenGV 音频压缩：IMA ADPCM 4bit，块内独立，抗丢包。
package codec

import "encoding/binary"

// BlockSamples 是每个压缩包承载的单声道样本数（10ms @ 48kHz）。
const BlockSamples = 480

// PacketSize 是固定包长：6 字节头 + 2 声道各 240 字节 nibble。
const PacketSize = 6 + BlockSamples

var stepTable = [89]int{
	7, 8, 9, 10, 11, 12, 13, 14, 16, 17, 19, 21, 23, 25, 28, 31,
	34, 37, 41, 45, 50, 55, 60, 66, 73, 80, 88, 97, 107, 118, 130, 143,
	157, 173, 190, 209, 230, 253, 279, 307, 337, 371, 408, 449, 494, 544, 598, 658,
	724, 796, 876, 963, 1060, 1166, 1282, 1411, 1552, 1707, 1878, 2066, 2272, 2499, 2749, 3024,
	3327, 3660, 4026, 4428, 4871, 5358, 5894, 6484, 7132, 7845, 8630, 9493, 10442, 11487, 12635, 13899,
	15289, 16818, 18500, 20350, 22385, 24623, 27086, 29794, 32767,
}

var indexTable = [16]int{-1, -1, -1, -1, 2, 4, 6, 8, -1, -1, -1, -1, 2, 4, 6, 8}

type state struct {
	idx  int
	pred int
}

func (s *state) encodeNibble(sample int) uint8 {
	step := stepTable[s.idx]
	diff := sample - s.pred
	var sign uint8
	if diff < 0 {
		sign = 8
		diff = -diff
	}
	code := uint8(0)
	if diff >= step {
		code = 4
		diff -= step
	}
	if diff >= step>>1 {
		code |= 2
		diff -= step >> 1
	}
	if diff >= step>>2 {
		code |= 1
	}
	vpdiff := step >> 3
	if code&4 != 0 {
		vpdiff += step
	}
	if code&2 != 0 {
		vpdiff += step >> 1
	}
	if code&1 != 0 {
		vpdiff += step >> 2
	}
	if sign != 0 {
		s.pred -= vpdiff
	} else {
		s.pred += vpdiff
	}
	if s.pred > 32767 {
		s.pred = 32767
	} else if s.pred < -32768 {
		s.pred = -32768
	}
	s.idx += indexTable[code|sign]
	if s.idx < 0 {
		s.idx = 0
	} else if s.idx > 88 {
		s.idx = 88
	}
	return code | sign
}

func (s *state) decodeNibble(code uint8) int16 {
	step := stepTable[s.idx]
	vpdiff := step >> 3
	if code&4 != 0 {
		vpdiff += step
	}
	if code&2 != 0 {
		vpdiff += step >> 1
	}
	if code&1 != 0 {
		vpdiff += step >> 2
	}
	if code&8 != 0 {
		s.pred -= vpdiff
	} else {
		s.pred += vpdiff
	}
	if s.pred > 32767 {
		s.pred = 32767
	} else if s.pred < -32768 {
		s.pred = -32768
	}
	s.idx += indexTable[code&0x0F]
	if s.idx < 0 {
		s.idx = 0
	} else if s.idx > 88 {
		s.idx = 88
	}
	return int16(s.pred)
}

// Encoder 把交错立体声 PCM16 压成定长 ADPCM 包。
type Encoder struct {
	st [2]state
}

func NewEncoder() *Encoder { return &Encoder{} }

// EncodePacket 需要 pcm 至少 BlockSamples*2 个 int16；返回 PacketSize 字节。
func (e *Encoder) EncodePacket(pcm []int16) []byte {
	if len(pcm) < BlockSamples*2 {
		return nil
	}
	out := make([]byte, PacketSize)
	for c := 0; c < 2; c++ {
		s := &e.st[c]
		out[c*3] = byte(s.idx)
		binary.LittleEndian.PutUint16(out[c*3+1:], uint16(int16(s.pred)))
	}
	for c := 0; c < 2; c++ {
		s := &e.st[c]
		base := 6 + c*(BlockSamples/2)
		for i := 0; i < BlockSamples; i += 2 {
			n1 := s.encodeNibble(int(pcm[i*2+c]))
			n2 := s.encodeNibble(int(pcm[(i+1)*2+c]))
			out[base+i/2] = n1 | n2<<4
		}
	}
	return out
}

// Decoder 解 ADPCM 包，包内自带初值，丢包不影响后续。
type Decoder struct {
	st [2]state
}

func NewDecoder() *Decoder { return &Decoder{} }

// DecodePacket 把 b 解成 BlockSamples*2 个交错 int16，返回写入的样本数。
func (d *Decoder) DecodePacket(b []byte, out []int16) int {
	if len(b) < PacketSize || len(out) < BlockSamples*2 {
		return 0
	}
	for c := 0; c < 2; c++ {
		s := &d.st[c]
		s.idx = int(b[c*3])
		if s.idx > 88 {
			s.idx = 88
		}
		s.pred = int(int16(binary.LittleEndian.Uint16(b[c*3+1:])))
	}
	for c := 0; c < 2; c++ {
		s := &d.st[c]
		base := 6 + c*(BlockSamples/2)
		for i := 0; i < BlockSamples; i++ {
			v := b[base+i/2]
			var nb uint8
			if i%2 == 0 {
				nb = v & 0x0F
			} else {
				nb = v >> 4
			}
			out[i*2+c] = s.decodeNibble(nb)
		}
	}
	return BlockSamples * 2
}
