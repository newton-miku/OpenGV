package webnative

import (
	"bytes"
	"errors"
	"net"
	"time"

	"opengv/internal/proto"
)

const (
	frameWindow     = 8
	maxFragments    = 4096
	maxPendingBytes = 12 << 20
	reorderDelay    = 160 * time.Millisecond
	maxAssemblyTime = 5 * time.Second
	videoTick       = 120 * time.Millisecond
	staticProbe     = 20 * time.Second
	videoTimeout    = 35 * time.Second
)

type partialFrame struct {
	chunks               [][]byte
	data                 []byte // contiguous only after every fragment is present
	got, size            int
	created, touched     time.Time
	idr, bad, needsPrior bool
}

// FrameID is a wrapping uint16. Delay a completed future AU briefly so that
// cross-frame reordering does not unnecessarily break a healthy reference chain.
// Bound payload, slots, per-frame metadata and partial-frame lifetime separately.
type videoQueue struct {
	frames                     map[uint16]*partialFrame
	next                       uint16
	bytes                      int
	started, played, decodable bool
}

func (q *videoQueue) remove(id uint16) {
	if f := q.frames[id]; f != nil {
		q.bytes -= f.size
		delete(q.frames, id)
	}
}

func (q *videoQueue) advance(id uint16) {
	q.next = id
	for k := range q.frames {
		if k-id >= frameWindow {
			q.remove(k)
		}
	}
}

func (q *videoQueue) push(pkt []byte, now time.Time) {
	h, ok := proto.ParseVideoFrag(pkt)
	if !ok || h.FragCount == 0 || h.FragCount > maxFragments || h.FragIdx >= h.FragCount || h.PayloadLen == 0 || h.PayloadLen > proto.VideoMTU || len(pkt) != 10+int(h.PayloadLen) {
		return
	}
	id, payload := h.FrameID, pkt[10:]
	if !q.started {
		q.frames = make(map[uint16]*partialFrame)
		q.next, q.started = id, true
	} else if d := int16(id - q.next); d < 0 {
		// Before the very first displayed IDR we can still accept an earlier AU.
		if q.played || d <= -frameWindow {
			return
		}
		q.advance(id)
	} else if d >= frameWindow {
		q.decodable = false
		q.advance(id - frameWindow + 1)
	}
	f := q.frames[id]
	if f != nil {
		if f.data != nil || f.bad {
			return
		}
		if len(f.chunks) != int(h.FragCount) {
			f.bad = true
			return
		}
		if prior := f.chunks[h.FragIdx]; prior != nil {
			if !bytes.Equal(prior, payload) {
				f.bad = true
			}
			return
		}
	}
	if q.bytes+len(payload) > maxPendingBytes {
		// An exhausted window cannot guarantee dependencies. Start a fresh chain
		// rather than recursing, overallocating or forwarding a partial picture.
		clear(q.frames)
		q.bytes, q.next, q.decodable, f = 0, id, false, nil
	}
	if f == nil {
		f = &partialFrame{chunks: make([][]byte, int(h.FragCount)), created: now}
		q.frames[id] = f
	}
	f.chunks[h.FragIdx] = bytes.Clone(payload)
	f.got++
	f.size += len(payload)
	q.bytes += len(payload)
	f.touched = now
	if f.got == len(f.chunks) {
		if f.got == 1 {
			f.data = f.chunks[0]
		} else {
			f.data = make([]byte, 0, f.size)
			for _, fragment := range f.chunks {
				f.data = append(f.data, fragment...)
			}
		}
		f.chunks = nil
		f.idr = proto.HasAnnexBIDR(f.data)
	}
}

// Only bypass a blocked head for an independently packaged IDR. Probe
// without cached SPS/PPS: skipped frames may have changed either set.
func (q *videoQueue) restartAtIDR() bool {
	for d := uint16(frameWindow - 1); d > 0; d-- {
		id := q.next + d
		f := q.frames[id]
		if f == nil || !f.idr || f.bad || f.needsPrior {
			continue
		}
		var probe parameterSets
		if _, key, ok := probe.prepare(f.data); ok && key {
			q.advance(id)
			q.decodable = false
			return true
		}
		// Completed payloads are immutable; avoid rescanning on every fragment.
		f.needsPrior = true
	}
	return false
}

func (q *videoQueue) flush(now time.Time, codec *parameterSets, emit func(bool, []byte) error) error {
	for len(q.frames) > 0 {
		f := q.frames[q.next]
		if f == nil {
			// Observe the missing slot for a short jitter interval. The next
			// real frame may be partial; never treat that as a decoder reset.
			distance := uint16(frameWindow)
			var oldest time.Time
			for id, later := range q.frames {
				distance = min(distance, id-q.next)
				if oldest.IsZero() || later.created.Before(oldest) {
					oldest = later.created
				}
			}
			if now.Sub(oldest) < reorderDelay {
				if q.restartAtIDR() {
					continue
				}
				return nil
			}
			q.next += distance
			q.decodable = false
			continue
		}
		waitingFragments := f.data == nil && !f.bad && now.Sub(f.touched) < reorderDelay && now.Sub(f.created) < maxAssemblyTime
		waitingFirstKey := f.data != nil && !q.played && !f.idr && now.Sub(f.created) < reorderDelay
		if waitingFragments || waitingFirstKey {
			if q.restartAtIDR() {
				continue
			}
			return nil
		}
		q.remove(q.next)
		q.next++
		if f.data == nil || f.bad {
			q.decodable = false
			continue
		}
		data, key, ok := codec.prepare(f.data)
		if !ok {
			q.decodable = false
			continue
		}
		if key {
			q.decodable = true
		}
		if len(data) == 0 || !q.decodable {
			continue
		}
		if err := emit(key, data); err != nil {
			return err
		}
		q.played = true
	}
	return nil
}

func (s *Session) receiveVideo(onFrame func(bool, []byte) error, first chan<- struct{}) error {
	// One reusable full-size buffer also detects oversized UDP datagrams on
	// Windows, where a short receive buffer can report WSAEMSGSIZE instead.
	buf := make([]byte, 65536)
	var queue videoQueue
	var tick, lastAsk time.Time
	lastFrame := time.Now()
	emit := func(key bool, au []byte) error {
		select {
		case <-s.done:
			return net.ErrClosed
		default:
		}
		if err := onFrame(key, au); err != nil {
			return err
		}
		lastFrame = time.Now()
		if first != nil {
			close(first)
			first = nil
		}
		return nil
	}
	for {
		now := time.Now()
		if !now.Before(tick) {
			tick = now.Add(videoTick)
			if err := s.video.SetReadDeadline(tick); err != nil {
				return net.ErrClosed
			}
		}
		n, err := s.video.Read(buf)
		now = time.Now()
		if err == nil {
			queue.push(buf[:n], now)
		} else {
			if errors.Is(err, net.ErrClosed) {
				return net.ErrClosed
			}
			var ne net.Error
			if !errors.As(err, &ne) || !ne.Timeout() {
				return errTransport
			}
		}
		if err := queue.flush(now, &s.codec, emit); err != nil {
			return err
		}
		// Idle desktop capture need not produce periodic frames. After a long
		// quiet period ask for the last picture; the native host can replay it.
		idle := now.Sub(lastFrame)
		if idle >= videoTimeout {
			return errors.New("视频流已超时，请检查被控端和局域网 UDP 连接")
		}
		if (!queue.decodable || idle >= staticProbe) && now.Sub(lastAsk) >= 500*time.Millisecond {
			lastAsk = now
			if err := s.RequestKeyframe(); err != nil {
				return err
			}
		}
	}
}
