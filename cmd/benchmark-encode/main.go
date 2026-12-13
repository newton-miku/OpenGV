//go:build windows && cgo

// benchmark-encode exercises only generated NV12. It never opens capture or a connection.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"runtime"
	"slices"
	"time"
	"unsafe"

	"opengv/internal/media"
	"opengv/internal/proto"
)

type config struct {
	w, h, fps, kbps, frames int
	preferHWDecode          bool
}

func (c config) validate() error {
	if c.w < 16 || c.w > 4096 || c.h < 16 || c.h > 4096 || (c.w|c.h)&1 != 0 || c.w*c.h > 4096*2160 {
		return errors.New("use even dimensions from 16 to 4096, at most 4096x2160 pixels")
	}
	if c.fps < 1 || c.fps > 240 || c.kbps < 1 || c.kbps > 200000 || c.frames < 12 || c.frames > 3600 {
		return errors.New("use 1..240 fps, 1..200000 kbps and 12..3600 frame offers")
	}
	return nil
}

func main() {
	var c config
	flag.IntVar(&c.w, "width", 320, "even frame width")
	flag.IntVar(&c.h, "height", 192, "even frame height")
	flag.IntVar(&c.fps, "fps", 30, "input rate and pacing (frames/sec)")
	flag.IntVar(&c.kbps, "kbps", 900, "requested H.264 bitrate (kbit/sec)")
	flag.IntVar(&c.frames, "frames", 60, "paced NV12 input offers, half dark then half bright")
	flag.BoolVar(&c.preferHWDecode, "prefer-hw-decode", false, "prefer D3D11 for the generated stream and report actual decoder output")
	inventory := flag.Bool("inventory", false, "list device capabilities and registered MFT candidates only; do not open any codec")
	flag.Parse()
	if err := run(c, *inventory); err != nil {
		fmt.Fprintln(os.Stderr, "CHECK=FAIL:", err)
		os.Exit(1)
	}
}

func run(c config, inventory bool) (err error) {
	if !inventory {
		if err := c.validate(); err != nil {
			return err
		}
		// The native encoder writes media.log relative to CWD. Keep it out
		// of the repository and out of any running host's diagnostics.
		cwd, getErr := os.Getwd()
		if getErr != nil {
			return getErr
		}
		dir, tempErr := os.MkdirTemp("", "opengv-codec-check-")
		if tempErr != nil {
			return tempErr
		}
		defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
		if err := os.Chdir(dir); err != nil {
			return err
		}
		defer func() { err = errors.Join(err, os.Chdir(cwd)) }()
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	closeCOM, err := media.OpenCOM()
	if err != nil {
		return err
	}
	defer closeCOM()
	if err := media.StartFoundation(); err != nil {
		return err
	}
	defer media.StopFoundation()
	if inventory {
		return printInventory()
	}
	return roundTrip(c)
}

func roundTrip(c config) error {
	enc, err := media.OpenEncoder(c.w, c.h, c.fps, c.kbps)
	if err != nil {
		return err
	}
	defer enc.Close()
	backend := "mf-software"
	if enc.HardwareMFT() {
		backend = "mf-hardware-async"
	}
	dec, err := media.OpenDecoderPreferred(c.w, c.h, c.fps, c.preferHWDecode)
	if err != nil {
		return err
	}
	defer dec.Close()
	fmt.Printf("SELECTED tx=%s rx_transform_by_code=CLSID_MSH264DecoderMFT size=%dx%d fps=%d requested_kbps=%d rx_prefer_d3d11=%t\n", backend, c.w, c.h, c.fps, c.kbps, c.preferHWDecode)

	px := c.w * c.h
	nv := make([]byte, px*3/2)
	for i := px; i < len(nv); i++ {
		nv[i] = 128
	}
	var nonempty, fed, pictures, idrs, decodedBytes int
	needIDR := true
	var d3dPics, memoryPics, rebuilds int
	var bytes uint64
	var dark, brightAfterDark bool
	var firstPic time.Duration
	encCalls, decCalls := make([]time.Duration, 0, c.frames), make([]time.Duration, 0, c.frames)
	freq := qpcFrequency()
	start := time.Now()
	next := start
	for i := range c.frames {
		time.Sleep(time.Until(next))
		next = time.Now().Add(time.Second / time.Duration(c.fps)) // no catch-up burst
		if i == 0 || i == c.frames/2 {
			y := byte(40)
			if i != 0 {
				y = 205
			}
			for j := range px {
				nv[j] = y
			}
		}
		if needIDR {
			enc.ForceKeyFrame()
		}
		t := qpcTick()
		au, _ := enc.EncodeNV12(unsafe.Pointer(&nv[0]), len(nv))
		encCalls = recordCall(encCalls, t, qpcTick(), freq)
		if len(au) != 0 {
			nonempty++
			bytes += uint64(len(au))
			if proto.HasAnnexBIDR(au) {
				idrs++
				needIDR = false
			}
			if !needIDR {
				t = qpcTick()
				dec.Feed(au)
				decCalls = recordCall(decCalls, t, qpcTick(), freq)
				fed++
			}
		}
		if dec.TakeRecoveryRequest() {
			needIDR = true
			rebuilds++
		}
		if err := dec.RecoveryError(); err != nil {
			return err
		}
		for {
			p, w, h, n, ok := dec.NextRawSized()
			if !ok {
				break
			}
			if p == nil || w != c.w || h != c.h || n != len(nv) {
				dec.Pop()
				return fmt.Errorf("unexpected decoded layout: %dx%d %d bytes, want %dx%d %d", w, h, n, c.w, c.h, len(nv))
			}
			switch dec.Path() {
			case "d3d11":
				d3dPics++
			case "system-memory":
				memoryPics++
			default:
				dec.Pop()
				return errors.New("unclassified decoded picture")
			}
			y := unsafe.Slice((*byte)(p), n)[(h/2)*w+w/2]
			dec.Pop() // no borrowed data escapes past this point
			dark = dark || y < 80
			brightAfterDark = brightAfterDark || (i >= c.frames/2 && dark && y > 165)
			decodedBytes = n
			pictures++
			if pictures == 1 {
				firstPic = time.Since(start)
			}
		}
	}
	elapsed := time.Since(start)
	fmt.Printf("OBSERVED offers=%d nonempty_buffers=%d bytes=%d idr_buffers=%d fed=%d decoded=%d decoded_nv12_bytes_per_picture=%d dark=%t bright_after_dark=%t decoder_errors=%d d3d11_pictures=%d system_memory_pictures=%d rebuilds=%d\n", c.frames, nonempty, bytes, idrs, fed, pictures, decodedBytes, dark, brightAfterDark, dec.ErrCount(), d3dPics, memoryPics, rebuilds)
	fmt.Printf("THROUGHPUT target_fps=%d decoded_fps=%.2f render=not-tested\n", c.fps, float64(pictures)/elapsed.Seconds())
	fmt.Printf("TIMING wall_ms=%.2f first_picture_from_start_ms=%.2f call_clock=QPC", ms(elapsed), ms(firstPic))
	printCallTimes("encode", encCalls, c.frames)
	printCallTimes("decode_feed", decCalls, fed)
	fmt.Println()
	if idrs == 0 || pictures < 3 || !dark || !brightAfterDark || dec.ErrCount() != 0 {
		return errors.New("expected an Annex B IDR, valid NV12 pictures and the dark-to-bright transition with zero decoder errors")
	}
	rx, hw := "system-memory-NV12", "not-tested"
	if c.preferHWDecode {
		hw = "not-observed"
	}
	if d3dPics > 0 {
		rx, hw = "D3D11-NV12-readback", "verified-decoder-surface"
	}
	fmt.Printf("CHECK=PASS tx=H264/%s rx=%s rx_hw_decode=%s dedicated_NVENC=not-tested AV1=not-tested render=not-tested\n", backend, rx, hw)
	return nil
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

func recordCall(samples []time.Duration, start, end, freq int64) []time.Duration {
	if freq <= 0 || start < 0 || end < start {
		return samples
	}
	// Convert the difference, not an absolute tick; avoid integer overflow on slow calls.
	return append(samples, time.Duration(float64(end-start)*float64(time.Second)/float64(freq)))
}

func printCallTimes(name string, samples []time.Duration, expected int) {
	if expected == 0 || len(samples) != expected {
		fmt.Printf(" %s_call_timing=unavailable", name)
		return
	}
	slices.Sort(samples)
	fmt.Printf(" %s_call_p50_ms=%.3f %s_call_p95_ms=%.3f", name, ms(quantile(samples, 50)), name, ms(quantile(samples, 95)))
}

// quantile uses nearest rank on a nonempty, sorted slice.
func quantile(sorted []time.Duration, percent int) time.Duration {
	return sorted[(len(sorted)*percent+99)/100-1]
}
