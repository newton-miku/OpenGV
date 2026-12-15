//go:build windows && mygo_retained

package main

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"time"

	"opengv/internal/streamhud"
)

const demoWidth, demoHeight = 1280, 720

type previewState struct{ paused, hidden bool }

// A local, generated NV12 picture with dark tones, gradients, fine detail
// and a moving luminance sweep. No screen capture, network or input hook.
func demoBackdrop() []byte {
	const w, h = demoWidth, demoHeight
	pix := make([]byte, w*h*3/2)
	for x := 0; x < w; x++ {
		phase := float64(x) / w
		far := 370 + 65*math.Sin(phase*6.5) + 22*math.Cos(phase*14)
		near := 470 + 40*math.Cos(phase*5) + 74*math.Sin(phase*7)
		front := 575 + 90*math.Cos(phase*4) - 20*math.Sin(phase*16)
		for y := 0; y < h; y++ {
			d := math.Hypot(float64(x-814), float64(y-267))
			t := float64(y) / h
			glow := math.Max(0, 1-d/510)
			luma, u, v := 32+162*t+glow*39, 162-54*t-glow*21, 126+20*t+19*glow
			switch {
			case float64(y) > front:
				luma, u, v = 50-25*t, 145, 120
			case float64(y) > near:
				luma, u, v = 100-55*t, 153, 105
			case float64(y) > far:
				luma, u, v = 99-25*t+glow*22, 147, 115
			case d < 79:
				luma, u, v = 229, 104, 140
			case y < 305 && (13*x+37*y+x*y)%7109 == 1:
				luma = 192
			}
			pix[y*w+x] = byte(luma)
			if y%2 == 0 && x%2 == 0 {
				i := w*h + (y/2)*w + x
				pix[i], pix[i+1] = byte(u), byte(v)
			}
		}
	}
	return pix
}

func demoSweep(base []byte, step int) []byte {
	const w, h = demoWidth, demoHeight
	pix := bytes.Clone(base)
	x := (step * 5) % w
	for y := 0; y < h; y++ {
		for dx := 0; dx < 24 && x >= dx; dx++ {
			i := y*w + x - dx
			pix[i] += byte((24 - dx) / 3)
			if dx == 0 {
				pix[i] = 235
			}
		}
	}
	return pix
}

func (f *feed) preview(ctx context.Context, changes <-chan previewState) {
	const framePeriod = time.Second / 60
	start := time.Now()
	m := meter{start: start}
	// Wait for the first WindowHidden snapshot. Stop both clocks when idle;
	// the retained image stays available for resize, HUD and restore.
	stats := time.NewTicker(time.Second)
	stats.Stop()
	defer stats.Stop()
	frames := time.NewTicker(framePeriod)
	frames.Stop()
	defer frames.Stop()
	var base []byte
	step := 0
	draw := func() {
		f.publish(f.pool.NV12(demoWidth, demoHeight, demoSweep(base, step), &f.drawn, &f.presented))
		step++
	}
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case state, ok := <-changes:
			if !ok || ctx.Err() != nil {
				return
			}
			frames.Stop()
			stats.Stop()
			if state.hidden {
				continue
			}
			// Exclude idle time from the next rate sample, not from the
			// session clock. Count the initial still as the first frame.
			now := time.Now()
			m.at, m.decoded, m.presented = now, f.decoded.Load(), f.presented.Load()
			if base == nil {
				base = demoBackdrop()
				if ctx.Err() != nil {
					return
				}
				draw() // A pause before the very first frame still shows a picture.
			}
			sample := streamhud.Sample{Duration: streamhud.Duration(now.Sub(start)),
				Transport: "本机预览", Resolution: fmt.Sprintf("%d × %d", demoWidth, demoHeight)}
			if state.paused {
				sample.Transport, sample.FPS = "预览已暂停", "0 fps"
			} else {
				frames.Reset(framePeriod)
				stats.Reset(time.Second)
			}
			f.report(sample.Rows())
		case <-stats.C:
			f.report(m.sample(f, time.Now(), true, 0).Rows())
		case <-frames.C:
			// No need to clone another 1.38 MB while the previous frame
			// is still waiting for its first paint.
			if f.drawn.Load() == f.decoded.Load() {
				draw()
			}
		}
	}
}
