package codec

import (
	"math"
	"testing"
)

func TestRoundTripSNR(t *testing.T) {
	enc := NewEncoder()
	dec := NewDecoder()
	var noise, signal float64
	peak := 0.0
	for blk := 0; blk < 120; blk++ {
		pcm := make([]int16, BlockSamples*2)
		for i := 0; i < BlockSamples; i++ {
			v := int16(12000 * math.Sin(2*math.Pi*440*float64(blk*BlockSamples+i)/48000))
			pcm[i*2] = v
			pcm[i*2+1] = v
		}
		p := enc.EncodePacket(pcm)
		if len(p) != PacketSize {
			t.Fatalf("packet size %d", len(p))
		}
		out := make([]int16, BlockSamples*2)
		if n := dec.DecodePacket(p, out); n != BlockSamples*2 {
			t.Fatalf("decoded %d", n)
		}
		if blk < 3 {
			continue
		}
		for i := range out {
			d := float64(out[i]) - float64(pcm[i])
			noise += d * d
			signal += float64(pcm[i]) * float64(pcm[i])
			if math.Abs(d) > peak {
				peak = math.Abs(d)
			}
		}
	}
	snr := 10 * math.Log10(signal/noise)
	t.Logf("SNR=%.1f dB peakErr=%.0f", snr, peak)
	if snr < 20 {
		t.Fatalf("SNR too low: %.1f", snr)
	}
}
