//go:build windows && mygo_retained

package main

import (
	"fmt"
	"log"
	"sync/atomic"
	"time"

	bridge "github.com/egoist/mygo/opengvbridge"
	"opengv/internal/desktopcore"
	"opengv/internal/streamhud"
)

// The decoding worker is the sole publisher. Drawing, transport and the
// one-second statistics clock never wait for it to copy or upload a frame.
type feed struct {
	video                     *bridge.RetainedVideo
	hidden                    <-chan bool
	pool                      bridge.Pool
	ready                     func()
	report                    func(streamhud.Sample)
	trace                     *watchTrace // optional; installed before the watch workers start
	drawn, presented, decoded atomic.Uint64
	bytes, completed, evicted atomic.Uint64
	receiver                  desktopcore.Receiver
	fallback                  atomic.Bool
}

func (f *feed) publish(frame *bridge.Video) {
	// The HUD and first-frame timeout count publications, not decoder
	// output. The latter advances even while watchOutput parks a frame.
	if f.video.Publish(frame) && f.decoded.Add(1) == 1 {
		f.ready()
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
	w, h := f.video.Size()
	stats := streamhud.Sample{Duration: streamhud.Duration(now.Sub(m.start))}
	if count > 0 {
		stats.FPS = fmt.Sprintf("%.1f fps", rate)
		stats.Resolution = fmt.Sprintf("%.0f × %.0f", w, h)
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
		log.Printf("OpenGV watch: %.0f × %.0f, decoded=%d drawn=%d presented=%d", w, h, count, f.drawn.Load(), presents)
	}
	if !m.confirmed && f.drawn.Load() >= 2 {
		m.confirmed = true
		log.Print("OpenGV watch frame updates confirmed")
	}
	m.at, m.decoded, m.presented = now, count, presents
	return stats
}
