package main

import (
	"fmt"
	"math"
	"opengv/internal/media"
	"runtime"
)

func main() {
	runtime.LockOSThread()
	if err := media.Init(); err != nil {
		fmt.Println("init:", err)
		return
	}
	defer media.Shutdown()
	media.CoInit()
	enc, err := media.OpenAudioEncoder(128)
	if err != nil {
		fmt.Println("enc:", err)
		return
	}
	dec, err := media.OpenAudioDecoder()
	if err != nil {
		fmt.Println("dec:", err)
		return
	}
	defer dec.Close()
	defer enc.Close()

	var adts []byte
	var packets int
	const blocks = 100 // 100 x 480 样本 = 1 秒
	for b := 0; b < blocks; b++ {
		pcm := make([]int16, 480*2)
		for i := 0; i < 480; i++ {
			v := int16(9000 * math.Sin(2*math.Pi*440*float64(b*480+i)/48000))
			pcm[i*2] = v
			pcm[i*2+1] = v
		}
		out := enc.Encode(pcm)
		if len(out) > 0 {
			adts = append(adts, out...)
			packets++
		}
	}
	fmt.Printf("encoded packets=%d bytes=%d avg=%d\n", packets, len(adts), len(adts)/max(1, packets))

	var total int
	var peak int16
	total = 0
	for off := 0; off < len(adts); {
		n := adtsFrameLen(adts[off:])
		if n <= 0 {
			break
		}
		pcm := dec.Decode(adts[off : off+n])
		total += len(pcm) / 2
		for _, s := range pcm {
			if s > peak {
				peak = s
			}
			if -s > peak {
				peak = -s
			}
		}
		off += n
	}
	fmt.Printf("decoded frames=%d peak=%d (expect ~%d frames)\n", total, peak, blocks*480)
}

func adtsFrameLen(b []byte) int {
	if len(b) < 7 || b[0] != 0xFF || (b[1]&0xF0) != 0xF0 {
		return 0
	}
	return int(b[3]&0x03)<<11 | int(b[4])<<3 | int(b[5])>>5
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
