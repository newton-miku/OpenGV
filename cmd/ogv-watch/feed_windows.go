//go:build windows && mygo_retained

package main

import (
	"fmt"
	"log"
	"sync/atomic"
	"time"

	"opengv/internal/desktopcore"
	"opengv/internal/nativevideo"
	"opengv/internal/streamhud"
)

// The decoding worker is the sole publisher. Drawing, transport and the
// one-second statistics clock never wait for it to copy or upload a frame.
type feed struct {
	submit                    func(nativevideo.Frame) bool
	buffers                   watchBuffers
	sharedPresented           bool // render worker only
	hidden                    <-chan bool
	width, height             int // fixed before the first decoded increment
	ready                     func()
	renderFailed              func()
	report                    func(streamhud.Sample)
	trace                     *watchTrace // optional; installed before the watch workers start
	drawn, presented, decoded atomic.Uint64
	bytes, completed, evicted atomic.Uint64
	receiver                  desktopcore.Receiver
	fallback                  atomic.Bool
}

// A frame can be redrawn after resize or restore. Count its first draw and
// successful presentation separately, even when a texture ID is reused.
func (f *feed) publish(w, h int, frame watchFrame) bool {
	shared, serial := frame.handle != 0, frame.serial
	var drawn, presented, failed bool
	next := f.decoded.Load() + 1
	video := nativevideo.Frame{
		Width: w, Height: h, NV12: frame.pixels, Handle: frame.handle, TextureID: frame.id,
		OnDrawn: func() {
			if !drawn {
				drawn = true
				f.drawn.Add(1)
			}
		},
		OnPresented: func() {
			if !presented {
				presented = true
				if f.trace != nil {
					f.trace.lastPresented.Store(serial)
				}
				if shared && !f.sharedPresented {
					f.sharedPresented = true
					log.Print("OpenGV shared D3D11 video")
				}
				if f.presented.Add(1) == 1 {
					log.Print("OpenGV DXGI video presented")
				}
			}
		},
		OnFailure: func(error) {
			failed = true
			f.failedFrame(shared)
		},
	}
	if f.trace != nil || frame.pixels != nil {
		pixels := frame.pixels
		video.Release = func() {
			// Release is terminal. A pending frame can be replaced on the
			// producer, but never while the render worker is using it.
			// Rejection releases synchronously, before the counter advances.
			if f.trace != nil && !drawn && !presented && !failed && f.decoded.Load() >= next {
				f.trace.coalesced.Add(1)
			}
			if pixels != nil {
				select {
				case f.buffers <- pixels:
				default:
				}
			}
		}
	}
	// Submit owns the pixels and handle even if shutdown races this call.
	if !f.submit(video) {
		f.failedFrame(shared)
		return false
	}
	// The HUD and first-frame timeout count publications, not decoder
	// output. The latter advances even while watchOutput parks a frame.
	if next == 1 {
		f.width, f.height = w, h
	}
	if f.decoded.Add(1) == 1 {
		f.ready()
	}
	return true
}

func (f *feed) failedFrame(shared bool) {
	if shared {
		f.fallback.Store(true)
	} else if f.renderFailed != nil {
		f.renderFailed()
	}
}

type meter struct {
	start, at          time.Time
	decoded, presented uint64
	confirmed          bool
}

func (m *meter) sample(f *feed, now time.Time, demo bool, rtt time.Duration) streamhud.Sample {
	dt := now.Sub(m.at).Seconds()
	if dt <= 0 {
		return streamhud.Sample{}
	}
	count, presents := f.decoded.Load(), f.presented.Load()
	fps := float64(count-m.decoded) / dt
	rate := fps
	if presents != 0 {
		rate = float64(presents-m.presented) / dt
	}
	stats := streamhud.Sample{Duration: streamhud.Duration(now.Sub(m.start))}
	if count > 0 {
		stats.FPS = fmt.Sprintf("%.1f fps", rate)
		stats.Resolution = fmt.Sprintf("%d × %d", f.width, f.height)
		if fps > 0 {
			stats.Interval = fmt.Sprintf("%.1f ms", 1000/fps)
		}
	}
	if demo {
		stats.Transport = "本机预览"
	} else {
		stats.Transport = "LAN P2P"
		stats.Bitrate = streamhud.Bitrate(float64(f.bytes.Swap(0)) * 8 / 1000 / dt)
		completed, lost := f.completed.Swap(0), f.evicted.Swap(0)
		if f.trace != nil {
			f.trace.sample(f, now.Sub(m.start), completed)
		}
		if total := completed + lost; total != 0 {
			stats.Loss = fmt.Sprintf("%.1f%%", float64(lost)*100/float64(total))
		}
		if rtt > 0 {
			stats.RTT = fmt.Sprintf("%.1f ms", float64(rtt)/float64(time.Millisecond))
		}
	}
	if m.decoded == 0 && count != 0 {
		log.Printf("OpenGV watch: %s, decoded=%d drawn=%d presented=%d", stats.Resolution, count, f.drawn.Load(), presents)
	}
	if !m.confirmed && f.drawn.Load() >= 2 {
		m.confirmed = true
		log.Print("OpenGV watch frame updates confirmed")
	}
	m.at, m.decoded, m.presented = now, count, presents
	return stats
}
