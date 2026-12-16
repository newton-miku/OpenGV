package host

import (
	"slices"
	"time"
)

// The video worker owns this bounded history. No timestamps, frame IDs,
// payloads, or per-frame events leave the host. Only two optional percentiles
// travel in the existing rate report.
type videoTiming struct {
	// A codec can return an older submission. Match the exact non-zero
	// receipt or leave acquisition time unknown, never guess by FIFO order.
	captures [32]struct {
		tag uint64
		at  time.Time
	}
	ratesAt                 time.Time
	prevCapture, prevEncode uint64
	samples                 [768]struct { // full 3-second window at 240 FPS
		at           time.Time
		write, total uint32 // microseconds, 0 means not measured
	}
	next, n            int
	writeP95, totalP95 uint32
}

func (s *session) resetVideoRates() {
	s.ratesReady, s.captureFPS10, s.encodeFPS10 = false, 0, 0
	if s.videoTiming != nil {
		*s.videoTiming = videoTiming{}
	}
}

// Totals used for logging are monotonic across display and codec changes.
// Use a new baseline, not those lifetime totals, when measuring a new source.
func (s *session) sampleVideoRates(now time.Time, captured, out uint64) bool {
	v := s.videoTiming
	if v == nil {
		return false
	}
	dt := now.Sub(v.ratesAt)
	if !v.ratesAt.IsZero() && dt < time.Second {
		return false
	}
	if !v.ratesAt.IsZero() {
		s.captureFPS10 = uint32(float64(captured-v.prevCapture)*10/dt.Seconds() + .5)
		s.encodeFPS10 = uint32(float64(out-v.prevEncode)*10/dt.Seconds() + .5)
		s.ratesReady = true
		v.sample(now)
	}
	v.prevCapture, v.prevEncode, v.ratesAt = captured, out, now
	return s.ratesReady
}

func (v *videoTiming) capture(tag uint64, now time.Time) {
	if tag != 0 {
		c := &v.captures[tag%uint64(len(v.captures))]
		// Identical repaints can retain an unconfirmed tag. Count from
		// the actual change, not the last repaint before it was written.
		if c.tag == tag {
			return
		}
		c.tag, c.at = tag, now
	}
}

func timingUS(d time.Duration) uint32 {
	if d < 0 || d > 10*time.Second {
		return 0
	}
	return uint32(max(1, d.Microseconds()))
}

// Only successful local writes count. A replay has a real write time but
// must not add a second end-to-end sample for the same capture. Local write
// includes any sender pacing, not network delivery or peer display.
func (v *videoTiming) written(tag uint64, start, done time.Time) {
	write := timingUS(done.Sub(start))
	if write == 0 {
		return
	}
	s := &v.samples[v.next]
	s.at, s.write, s.total = done, write, 0
	v.next = (v.next + 1) % len(v.samples)
	v.n = min(v.n+1, len(v.samples))
	if tag != 0 {
		c := &v.captures[tag%uint64(len(v.captures))]
		if c.tag == tag {
			c.tag = 0
			if !c.at.After(start) {
				s.total = timingUS(done.Sub(c.at))
			}
		}
	}
}

func videoP95(values []uint32) uint32 {
	if len(values) < 20 {
		return 0
	}
	slices.Sort(values)
	return values[(95*len(values)-1)/100]
}

// Once per rate interval, not in the encoder's per-fragment path.
func (v *videoTiming) sample(now time.Time) {
	var writes, totals [len(v.samples)]uint32
	nw, nt := 0, 0
	for _, s := range v.samples[:v.n] {
		if age := now.Sub(s.at); age < 0 || age >= 3*time.Second {
			continue
		}
		writes[nw] = s.write
		nw++
		if s.total != 0 {
			totals[nt] = s.total
			nt++
		}
	}
	v.writeP95, v.totalP95 = videoP95(writes[:nw]), videoP95(totals[:nt])
}
