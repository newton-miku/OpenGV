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

// Only for forced NV12 on an admitted high-rate LAN. A stalled decoder,
// shared textures (including their fallback) and WAN paths never qualify.
type readbackPlan struct {
	until, recent, refill time.Time
	minAge                time.Duration
	left, credits         int
	steady                bool
}

const readbackBurstLimit = 4

// Reserve at most one additional pair from the already allocated startup
// FIFO. This protects the reference chain when a single Map + copy takes
// longer than three frame periods. No extra buffering before playback:
// whenever a unit is available the decoder takes it immediately.
const readbackProgress = 40 * time.Millisecond

func (l *liveLink) readbackQueueLimit() int {
	if until := l.readbackUntil.Load(); until > 0 {
		if elapsed := time.Since(l.started); elapsed >= 0 && int64(elapsed) < until {
			return liveQueueDepth + 2
		}
	}
	return liveQueueDepth
}

func (l *liveLink) newReadbackPlan(s proto.ServerInfo, prefer bool) readbackPlan {
	if !prefer || l.decoderReady == nil || l.presenter.allowGPU || l.desktop != nil || l.watchOnly || l.videoOnly ||
		s.FPS < 120 || s.FPS > 240 || uint64(s.Width)*uint64(s.Height) < 3840*2160 {
		return readbackPlan{}
	}
	return readbackPlan{until: l.frameClock.Now().Add(time.Second), minAge: 2 * time.Second / time.Duration(s.FPS), left: 4}
}

// The first second retains the original four-attempt ceiling. Afterwards
// pressure begins at the normal depth, including the head we just took.
// Spend up to four credits on a burst, earning one per four frame periods.
// Neither budget permits waiting for a successor or skipping a compressed AU.
func (r *readbackPlan) admit(now time.Time, u sessionAccessUnit, remaining int, requests liveKeyframeBudget) bool {
	if r.minAge == 0 || remaining < liveQueueDepth-1 || u.held != 0 || u.queuedAt.IsZero() {
		return false
	}
	r.steady = !now.Before(r.until)
	if !r.steady {
		return r.left > 0 && remaining >= liveQueueDepth && requests.last.IsZero() && now.Sub(u.queuedAt) >= r.minAge
	}
	// Complete successors can arrive in a burst; a full regular FIFO and
	// a head already one period behind leave little room for another Map.
	if now.Sub(u.queuedAt) < r.minAge/2 || requests.pictures < fastRecoveryPictures ||
		r.recent.IsZero() || now.Before(r.recent) || now.Sub(r.recent) > readbackProgress {
		return false
	}
	period := 2 * r.minAge
	if now.Before(r.refill) {
		return false
	}
	if r.refill.IsZero() || now.Sub(r.refill) >= readbackBurstLimit*period {
		r.credits, r.refill = readbackBurstLimit, now
	} else if n := now.Sub(r.refill) / period; n > 0 {
		r.credits = min(readbackBurstLimit, r.credits+int(n))
		r.refill = r.refill.Add(n * period)
	}
	return r.credits > 0
}

// A held picture is neither output nor proof that a replacement succeeded.
// Publish progress to the receiver only after the entire drain completed.
func (r *readbackPlan) completed(l *liveLink, server proto.ServerInfo, part readbackPart, result media.ReadbackResult, outputs uint64, finished time.Time, eligible bool) readbackMerge {
	if outputs != 0 {
		r.recent = finished
	}
	// A held head has not finished the pair. Leave the last deadline
	// untouched until its successor proves progress or reports a problem.
	// The receiver consults it only after the startup FIFO has shrunk.
	if !eligible || l.started.IsZero() || result != media.ReadbackHeld && (outputs == 0 || part == readHead) {
		l.readbackUntil.Store(0)
	} else if outputs != 0 && l.checkReadbackSettings(server) {
		l.readbackUntil.Store(int64(time.Since(l.started) + readbackProgress))
	}
	if part == readNext && result == media.ReadbackReplaced && outputs == 1 {
		if r.steady {
			return pressureMerge
		}
		now := time.Now()
		l.lastReadbackMerge.Store(&now)
		return coldMerge
	}
	if part != readNormally && result != media.ReadbackHeld {
		l.lastReadbackMerge.Store(nil)
	}
	return noMerge
}

// Never approve a new pair or extend a lease on lock contention. Let a
// previous lease expire on its original clock, but revoke it immediately
// on positive evidence of a settings or decoder path change.
func (l *liveLink) checkReadbackSettings(server proto.ServerInfo) bool {
	if l.presenter.fallbackGPU.Load() {
		l.readbackUntil.Store(0)
		return false
	}
	if !l.presenter.mu.TryLock() {
		return false
	}
	defer l.presenter.mu.Unlock()
	q := &l.presenter.model.quality
	// Use the handshake cadence only until the host advertises a change.
	// A new size or pending target invalidates the queue-age calculation.
	stable := !l.presenter.model.displayBusy && !l.presenter.model.ended &&
		(q.appliedFPS == 0 || q.appliedFPS == int32(server.FPS)) &&
		(q.pendingSettings.FPS == 0 || q.pendingSettings.FPS == server.FPS) &&
		(q.negWidth == 0 && q.negHeight == 0 || q.negWidth == int(server.Width) && q.negHeight == int(server.Height)) &&
		q.appliedCol == proto.QualityColorStandard && q.color == proto.QualityColorStandard &&
		q.pendingSettings.Color == proto.QualityColorStandard && q.deferredManual == nil
	if !stable {
		l.readbackUntil.Store(0)
	}
	return stable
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
func (r *readbackPlan) dispatch(now time.Time, u sessionAccessUnit, q <-chan sessionAccessUnit, requests liveKeyframeBudget, decode func(sessionAccessUnit, readbackPart) error) error {
	if r.admit(now, u, len(q), requests) {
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
				if r.steady {
					r.credits--
				} else {
					r.left--
				}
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
