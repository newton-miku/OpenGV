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
	request  proto.VideoRepair
	epoch    uint64
	deadline time.Time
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
		select {
		case r.offers <- repairOffer{req, epoch, held.Add(lanReorderGrace)}:
		default:
		}
	}
}

// Reserve one millisecond for application and scheduler overhead. No
// recent measured RTT means there is no basis to attempt repair.
func (l *liveLink) repairInTime(offer repairOffer, now time.Time) bool {
	if l.repair == nil || !l.repair.enabled.Load() || l.repair.epoch.Load() != offer.epoch ||
		l.ctrl == nil || l.desktop != nil || l.watchOnly || l.videoOnly {
		return false
	}
	if !l.pingMu.TryLock() {
		return false
	}
	defer l.pingMu.Unlock()
	age := now.Sub(l.lastPong)
	return !l.lastPong.IsZero() && age >= 0 && age <= liveRTTFreshness && l.rtt >= 0 &&
		l.rtt+time.Millisecond <= offer.deadline.Sub(now)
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
				(n >= 8 && now.Sub(sent[n%8]) < time.Second) || !l.writeMu.TryLock() {
				continue
			}
			if !l.repairInTime(offer, time.Now()) || ctx.Err() != nil {
				l.writeMu.Unlock()
				continue
			}
			sent[n%8] = now
			n++
			err := l.writeRepair(offer)
			l.writeMu.Unlock()
			if err != nil {
				return err
			}
		}
	}
}

func (l *liveLink) writeRepair(offer repairOffer) error {
	var b [4 + proto.VideoRepairSize]byte
	binary.LittleEndian.PutUint32(b[:], proto.CtrlVideoRepair)
	copy(b[4:], offer.request.Marshal())
	// All control writes set their own deadlines while holding writeMu.
	if err := l.ctrl.SetWriteDeadline(offer.deadline); err != nil {
		return nil // optional, no bytes sent
	}
	n, err := l.ctrl.Write(b[:])
	if n == 0 && errors.Is(err, os.ErrDeadlineExceeded) {
		return nil // no partial message to corrupt the stream
	}
	if err == nil && n != len(b) {
		err = io.ErrShortWrite
	}
	if err != nil {
		_ = l.ctrl.Close()
	}
	return err
}
