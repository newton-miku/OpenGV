package main

import (
	"time"

	"opengv/internal/desktopcore"
	"opengv/internal/media"
	"opengv/internal/proto"
)

type pairDecoder interface {
	FeedReadbackPair(au []byte, deferCurrent bool) media.ReadbackResult
}

type readbackPart uint8

const (
	readNormally readbackPart = iota
	readHead
	readNext
)

// Limited to cold, forced NV12 readback. Never change the normal shared path,
// its failure recovery, or a slow connection to try to hide decoder pressure.
type readbackWarmup struct {
	until  time.Time
	minAge time.Duration
	left   int
}

func (l *liveLink) newReadbackWarmup(s proto.ServerInfo, prefer bool) readbackWarmup {
	if !prefer || l.decoderReady == nil || l.presenter.allowGPU || l.desktop != nil || l.watchOnly || l.videoOnly ||
		s.FPS < 120 || s.FPS > 240 || uint64(s.Width)*uint64(s.Height) < 3840*2160 {
		return readbackWarmup{}
	}
	return readbackWarmup{until: l.frameClock.Now().Add(time.Second), minAge: 2 * time.Second / time.Duration(s.FPS), left: 4}
}

func (l *liveLink) readbackStable(server proto.ServerInfo) bool {
	if l.presenter.fallbackGPU.Load() || !l.presenter.mu.TryLock() {
		return false
	}
	defer l.presenter.mu.Unlock()
	q := &l.presenter.model.quality
	// Use the handshake cadence only until the host advertises a change.
	// A new size or pending target invalidates the queue-age calculation.
	return !l.presenter.model.displayBusy && !l.presenter.model.ended &&
		(q.appliedFPS == 0 || q.appliedFPS == int32(server.FPS)) &&
		(q.pendingSettings.FPS == 0 || q.pendingSettings.FPS == server.FPS) &&
		(q.negWidth == 0 && q.negHeight == 0 || q.negWidth == int(server.Width) && q.negHeight == int(server.Height)) &&
		q.appliedCol == proto.QualityColorStandard && q.color == proto.QualityColorStandard &&
		q.pendingSettings.Color == proto.QualityColorStandard && q.deferredManual == nil
}

// Start shrinking at the usual deadline. Only allow a decoder with very
// recent positive proof of catch-up to finish draining its cold backlog.
// Never increase capacity or wait for a packet/decoder, and never extend
// beyond the smaller of the progress deadline and 112 ms from first data.
func (l *liveLink) coldQueueLimit(now, until time.Time, queued, capacity int) int {
	if queued < liveQueueDepth || queued >= capacity || now.Sub(until) >= 32*time.Millisecond {
		return liveQueueDepth
	}
	last := l.lastReadbackMerge.Load()
	if last == nil || now.Before(*last) || now.Sub(*last) >= 20*time.Millisecond {
		return liveQueueDepth
	}
	limit := queued + 1
	if old := l.receiver.QueueLimit; old > 0 {
		limit = min(limit, old)
	}
	return max(liveQueueDepth, limit)
}

// Peek by consuming at most one unit already in the FIFO. The producer can
// empty it during an IDR. Never wait for the next frame; every removed unit
// still runs through the ordinary ordering, recovery and codec checks.
func (r *readbackWarmup) dispatch(now time.Time, u sessionAccessUnit, q <-chan sessionAccessUnit, decode func(sessionAccessUnit, readbackPart) error) error {
	if !now.Before(r.until) {
		r.left = 0
	}
	if r.left > 0 && len(q) >= liveQueueDepth && now.Sub(u.queuedAt) >= r.minAge && !u.queuedAt.IsZero() && u.held == 0 {
		pps := desktopcore.AVCReadbackPPS(u.data)
		if pps < 0 {
			return decode(u, readNormally)
		}
		select {
		case v, ok := <-q:
			if !ok {
				break
			}
			head, next := readNormally, readNormally
			if v.id == u.id+1 && !v.queuedAt.Before(u.queuedAt) && !v.queuedAt.After(now) && v.held == 0 && pps == desktopcore.AVCReadbackPPS(v.data) {
				head, next = readHead, readNext
				r.left--
			}
			if err := decode(u, head); err != nil {
				return err
			}
			return decode(v, next)
		default:
		}
	}
	return decode(u, readNormally)
}
