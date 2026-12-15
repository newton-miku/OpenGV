package main

import (
	"slices"
	"sync"
	"time"
)

const (
	liveInputSampleLimit = 512
	liveInputWindow      = 3 * time.Second
)

// Store only elapsed times, not input events, event types or wall-clock times.
type liveInputSample struct {
	done, wait, write time.Duration
}

type liveInputLatency struct {
	// Protected by the queue mutex. Only the sender appends samples.
	ring        [liveInputSampleLimit]liveInputSample
	next, count int
	readAfter   time.Duration

	// An early poll may expire part of the last snapshot, but must not
	// resample the sender. Filter and sort outside the queue mutex.
	readMu      sync.Mutex
	snapshot    [liveInputSampleLimit]liveInputSample
	oldest      time.Duration
	wait, write time.Duration
	samples     int
}

// Called with q.mu held. Invalidate the read cache as well as the ring.
func (l *liveInputLatency) reset() {
	l.next, l.count, l.readAfter = 0, 0, 0
}

func (q *liveInputQueue) recordLatency(queued, start, done time.Duration) {
	if queued < 0 || start < queued || done < start {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	// Only this sender can consume resetAck, on its next iteration. A reset
	// during a write must not let that old item repopulate the new window.
	if q.resetAck != nil {
		return
	}
	l := &q.latency
	l.ring[l.next] = liveInputSample{done: done, wait: start - queued, write: done - start}
	l.next = (l.next + 1) % len(l.ring)
	l.count = min(l.count+1, len(l.ring))
}

// latencyP95 takes at most one snapshot per second. The window is based on
// completed writes; an early poll never returns an expired snapshot.
func (q *liveInputQueue) latencyP95(now time.Time) (wait, write time.Duration, samples int) {
	if q == nil {
		return 0, 0, 0
	}
	at := now.Sub(q.started)
	if at < 0 {
		return 0, 0, 0
	}
	l := &q.latency
	l.readMu.Lock()
	defer l.readMu.Unlock()

	q.mu.Lock()
	if l.count == 0 || at < l.readAfter-time.Second {
		q.mu.Unlock()
		return 0, 0, 0
	}
	fresh := at >= l.readAfter
	if fresh {
		l.samples = copy(l.snapshot[:], l.ring[:l.count])
		l.readAfter = at + time.Second
	}
	q.mu.Unlock()
	if !fresh && at-l.oldest < liveInputWindow {
		return l.wait, l.write, l.samples
	}

	var waits, writes [liveInputSampleLimit]time.Duration
	l.oldest = at
	for _, s := range l.snapshot[:l.samples] {
		if age := at - s.done; age < 0 || age >= liveInputWindow {
			continue
		}
		l.snapshot[samples] = s
		l.oldest = min(l.oldest, s.done)
		waits[samples], writes[samples] = s.wait, s.write
		samples++
	}
	if samples == 0 {
		l.wait, l.write, l.samples = 0, 0, 0
		return 0, 0, 0
	}
	slices.Sort(waits[:samples])
	slices.Sort(writes[:samples])
	i := (95*samples - 1) / 100 // nearest rank, zero based
	l.wait, l.write, l.samples = waits[i], writes[i], samples
	return l.wait, l.write, l.samples
}
