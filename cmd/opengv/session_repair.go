package main

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"sync/atomic"
	"time"

	"opengv/internal/proto"
)

type lanRepair struct {
	enabled atomic.Bool
	epoch   atomic.Uint64
	offers  chan repairOffer
}

type repairOffer struct {
	request   proto.VideoRepair
	epoch     uint64
	deadline  time.Time
	holdStart time.Time // producer's frame-clock reading, not a Go deadline
}

func newLANRepair() *lanRepair {
	return &lanRepair{offers: make(chan repairOffer, 1)}
}

// Called only on changes of the receiver's one held dependent. Do not
// wait on a control writer, or extend the existing keyframe deadline.
func (l *liveLink) offerRepair(held time.Time) {
	r := l.repair
	epoch := r.epoch.Add(1) // invalidate a queued offer even on natural recovery
	if held.IsZero() || !r.enabled.Load() {
		return
	}
	if req, ok := l.receiver.MissingReference(); ok {
		offer := repairOffer{request: req, epoch: epoch, deadline: held.Add(lanReorderGrace), holdStart: l.holdStart}
		select {
		case r.offers <- offer:
		default:
			l.traceRepair(offer, time.Now(), 0, "queue-full")
		}
	}
}

// Synthetic loopback only. Do not log packet contents or frame IDs, or
// take a diagnostic lock between the budget check and the actual write.
func (l *liveLink) traceRepair(offer repairOffer, now time.Time, rtt time.Duration, result string) {
	if l.presenter == nil || l.presenter.pipeline == nil {
		return
	}
	p := l.presenter.pipeline
	p.mu.Lock()
	p.interval.Repair = result
	p.interval.RepairAgeUS = (lanReorderGrace - offer.deadline.Sub(now)).Microseconds()
	p.interval.RepairRTTUS = rtt.Microseconds()
	p.mu.Unlock()
}

// Reserve one millisecond for application and scheduler overhead. No
// recent measured RTT means there is no basis to attempt repair. The
// empty reason is the only outcome which permits a write.
func (l *liveLink) repairWindow(offer *repairOffer, now time.Time) (time.Duration, string) {
	// A whole worker delay can fit inside one Windows clock tick. Only
	// shorten the local copy of the Go deadline, never move the gap timer.
	left := lanReorderGrace
	if end := l.frameClock.Stamp(now); !offer.holdStart.IsZero() && !end.IsZero() {
		left -= max(0, end.Sub(offer.holdStart))
	}
	if left < offer.deadline.Sub(now) {
		offer.deadline = now.Add(left)
	}
	if l.repair == nil || !l.repair.enabled.Load() || l.repair.epoch.Load() != offer.epoch ||
		l.ctrl == nil || l.desktop != nil || l.watchOnly || l.videoOnly {
		return 0, "inactive"
	}
	if !l.pingMu.TryLock() {
		return 0, "rtt-busy"
	}
	defer l.pingMu.Unlock()
	age := now.Sub(l.lastPong)
	if l.lastPong.IsZero() || age < 0 || age > liveRTTFreshness || l.rtt < 0 {
		return 0, "no-rtt"
	}
	if l.rtt+time.Millisecond > offer.deadline.Sub(now) {
		return l.rtt, "budget"
	}
	return l.rtt, ""
}

// One small TCP write, never queued behind a busy clipboard/control
// message. A late or missing repair still takes the normal IDR path.
func (l *liveLink) sendRepairs(ctx context.Context) error {
	var sent [8]time.Time
	var n uint64
	for {
		select {
		case <-ctx.Done():
			return nil
		case offer := <-l.repair.offers:
			now := time.Now()
			if (n > 0 && now.Sub(sent[(n-1)%8]) < 10*time.Millisecond) ||
				(n >= 8 && now.Sub(sent[n%8]) < time.Second) {
				l.traceRepair(offer, now, 0, "limited")
				continue
			}
			if !l.writeMu.TryLock() {
				l.traceRepair(offer, now, 0, "writer-busy")
				continue
			}
			check := time.Now()
			rtt, reason := l.repairWindow(&offer, check)
			if reason != "" || ctx.Err() != nil {
				l.writeMu.Unlock()
				if reason != "" {
					l.traceRepair(offer, check, rtt, reason)
				}
				continue
			}
			sent[n%8] = now
			n++
			result, err := l.writeRepair(offer)
			l.writeMu.Unlock()
			l.traceRepair(offer, check, rtt, result)
			if err != nil {
				return err
			}
		}
	}
}

func (l *liveLink) writeRepair(offer repairOffer) (string, error) {
	var b [4 + proto.VideoRepairSize]byte
	binary.LittleEndian.PutUint32(b[:], proto.CtrlVideoRepair)
	copy(b[4:], offer.request.Marshal())
	// All control writes set their own deadlines while holding writeMu.
	if err := l.ctrl.SetWriteDeadline(offer.deadline); err != nil {
		return "no-deadline", nil // optional, no bytes sent
	}
	n, err := l.ctrl.Write(b[:])
	if n == 0 && errors.Is(err, os.ErrDeadlineExceeded) {
		return "write-timeout", nil // no partial message to corrupt the stream
	}
	if err == nil && n != len(b) {
		err = io.ErrShortWrite
	}
	if err != nil {
		_ = l.ctrl.Close()
		return "write-failed", err
	}
	return "sent", nil
}
