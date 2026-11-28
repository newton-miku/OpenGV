// encdump —— 离线验证 cgo 媒体层：采集 -> H264 编码 -> 解码，打印计数。
package main

import (
	"fmt"
	"runtime"

	"opengv/internal/media"
)

func main() {
	runtime.LockOSThread()
	media.CoInit()
	if err := media.Init(); err != nil {
		fmt.Println("init:", err)
		return
	}
	defer media.Shutdown()
	ds := media.Displays()
	if len(ds) == 0 {
		fmt.Println("no displays")
		return
	}
	d := ds[0]
	cap, w, h, err := media.OpenCapture(0)
	if err != nil {
		fmt.Println("capture:", err)
		return
	}
	defer cap.Close()
	fmt.Printf("capture %dx%d\n", w, h)
	enc, err := media.OpenEncoder(w, h, 60, 12000)
	if err != nil {
		fmt.Println("encoder:", err)
		return
	}
	dec, err := media.OpenDecoder(w, h, 60)
	if err != nil {
		fmt.Println("decoder:", err)
		return
	}
	defer dec.Close()
	var frames, total int
	for i := 0; i < 120; i++ {
		frame, timeout, lost := cap.Next(200)
		if lost || timeout || len(frame) == 0 {
			continue
		}
		nal, key := enc.Encode(frame)
		if len(nal) == 0 {
			continue
		}
		frames++
		total += len(nal)
		dec.Feed(nal)
		got := 0
		for {
			_, _, _, ok := dec.NextRaw()
			if !ok {
				break
			}
			got++
			dec.Pop()
		}
		if i < 5 {
			fmt.Printf("frame %d: nal=%d key=%v out=%d\n", i, len(nal), key, got)
		}
	}
	fmt.Printf("frames=%d bytes=%d decIn=%d decOut=%d err=%d display=%s\n",
		frames, total, dec.InCount(), dec.OutCount(), dec.ErrCount(), d.Name)
}
