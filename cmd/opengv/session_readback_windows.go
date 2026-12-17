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

// Only for forced NV12 or a proven renderer stall on an admitted high-rate
// LAN. A failed texture import and WAN paths never qualify.
type readbackPlan struct {
	until, recent, refill time.Time
	quietSince            time.Time
	minAge                time.Duration
	left, credits         int
	steady, proven        bool
	pressurePairs         bool // modern codec steady pairs only after a verified rendering stall

	// Worker only. One recovery per full-rate interval after an
	// automatic switch, independent of the decoder's pair credits.
	lastProof time.Time
	lag       time.Duration
	fastQueue int  // backlog after the preceding sub-period delivery
	rebound   bool // one return to full rate, lost on the next break in delivery
	pairQueue int  // backlog after the last fast pair, plus one (zero is unproven)
	pairUsed  time.Time
}

const (
	readbackBurstLimit = 4
	readbackAdvance    = 2 // future credits, not extra queue slots
)

// An active readback normally has room for one extra pair. Only a driver
// that already proved it can catch up can borrow the rest of its burst
// budget. Both use the existing startup FIFO; neither waits to fill it.
const (
	readbackProgress = 40 * time.Millisecond
	readbackRegular  = liveQueueDepth + 2
	readbackHandoff  = readbackRegular + 2
	readbackSpike    = 60 * time.Millisecond
	readbackQuiet    = 200 * time.Millisecond
	readbackDrain    = 32 * time.Millisecond
	// Let the final in-flight read cross the 60 ms boundary by at
	// most one more 120 Hz frame, within the same nine-slot ceiling.
	readbackOverrun = 8 * time.Millisecond
)

func (l *liveLink) clearReadbackRoom() {
	l.readbackUntil.Store(0)
	l.readbackSpare.Store(0)
}

func (l *liveLink) readbackQueueLimit(queued int) int {
	until := l.readbackUntil.Load()
	if until == 0 || l.pressureReadback.Load() &&
		(l.presenter.fallbackGPU.Load() || len(l.presenter.displayRequests) != 0) {
		return liveQueueDepth
	}
	// Use the same clock as the worker's completed Feed. The session
	// start is just a common offset; these values are not Go deadlines.
	now := int64(l.frameClock.Now().Sub(l.started))
	if now < 0 {
		return liveQueueDepth
	}
	spare := l.readbackSpare.Load()
	if now < spare {
		// Borrow at most four existing startup slots. This doesn't
		// grant any pair credits or change the physical channel.
		return readbackRegular + readbackBurstLimit
	}
	// A second slow read can cross both deadlines while a proven burst
	// is already using the FIFO. Keep its existing ceiling for at most
	// one spike plus a final frame since the last output, within the drain.
	// Taking a pair from five leaves three queued. While output is still
	// recent, don't shrink the existing ceiling on that one packet and
	// evict the next reference. Overrun still requires four queued.
	if spare > 0 && now-spare < int64(readbackDrain) && l.receiver.QueueLimit > readbackRegular &&
		(queued >= readbackRegular-1 || queued == readbackRegular-2 && now < until) &&
		now-until < int64(readbackSpike+readbackOverrun-readbackProgress) && l.pressureReadback.Load() {
		return min(l.receiver.QueueLimit, readbackRegular+readbackBurstLimit)
	}
	if now >= until {
		return liveQueueDepth
	}
	// The first staging reads can overlap work already submitted to
	// the shared surfaces. Use two more of the existing startup slots
	// while readback is making progress, only in the first second.
	// Never wait for a successor or extend the 40 ms progress deadline.
	if l.pressureReadback.Load() && now < int64(time.Second) {
		return readbackHandoff
	}
	// With renewed output, allow a brief, non-growing drain. Do not
	// extend a stopped decoder's deadline or a previous spike's budget.
	if spare > 0 && now-spare < int64(readbackDrain) && queued >= readbackRegular && l.receiver.QueueLimit > readbackRegular {
		return min(l.receiver.QueueLimit, queued+1)
	}
	return readbackRegular
}

func (l *liveLink) newReadbackPlan(s proto.ServerInfo, prefer bool) readbackPlan {
	if !prefer || l.decoderReady == nil || l.presenter.allowGPU || l.desktop != nil || l.watchOnly || l.videoOnly ||
		s.FPS < 120 || s.FPS > 240 || uint64(s.Width)*uint64(s.Height) < 3840*2160 {
		return readbackPlan{}
	}
	return readbackBudget(l.frameClock.Now(), s.FPS)
}

func readbackBudget(start time.Time, fps uint32) readbackPlan {
	return readbackPlan{until: start.Add(time.Second), minAge: 2 * time.Second / time.Duration(fps), left: readbackBurstLimit}
}

// The first second retains the original four-attempt ceiling. Afterwards
// pressure begins at the normal depth, including the head we just took.
// Spend up to four credits on a burst, earning one per four frame periods.
// Neither budget permits waiting for a successor or skipping a compressed AU.
func (r *readbackPlan) admit(now time.Time, u sessionAccessUnit, remaining int, requests liveKeyframeBudget) bool {
	if r.minAge == 0 || remaining < liveQueueDepth-1 || u.reordered || u.held != 0 || u.queuedAt.IsZero() {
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
	if r.refill.IsZero() || now.Sub(r.refill) >= (readbackBurstLimit+readbackAdvance)*period {
		r.credits, r.refill = readbackBurstLimit, now
	} else if n := now.Sub(r.refill) / period; n > 0 {
		r.credits = min(readbackBurstLimit, r.credits+int(n))
		r.refill = r.refill.Add(n * period)
	}
	// Several slow copies can exhaust all ordinary credits just as the
	// five-slot FIFO fills. Only a proven replacement may bring forward
	// up to two refills. A negative balance is repaid at the same rate,
	// and dispatch still charges only valid, adjacent same-PPS pictures.
	return r.credits > 0 || r.proven && r.credits > -readbackAdvance &&
		remaining >= readbackRegular-2 && now.Sub(u.queuedAt) >= 3*r.minAge/2
}

// Carry a previously earned reserve across closely spaced stalls. A current
// single picture or a confirmed pair faster than two source periods can
// keep the reserve only up to 60 ms from that picture's original arrival.
func (r *readbackPlan) carryReserve(l *liveLink, arrival time.Time, elapsed, gap time.Duration, queued int, pair bool) {
	spare := time.Duration(l.readbackSpare.Load())
	if spare <= 0 || elapsed-spare >= readbackDrain || arrival.IsZero() || gap <= 0 || gap >= readbackSpike+readbackOverrun {
		return
	}
	latency := r.recent.Sub(arrival)
	if latency < 0 || latency >= readbackSpike {
		return
	}
	if pair {
		if !r.steady || gap >= r.minAge {
			return
		}
	} else if queued > 1 || latency > r.minAge {
		return
	}
	if deadline := elapsed - latency + readbackSpike; deadline > spare {
		l.readbackSpare.Store(int64(deadline))
	}
}

// Not every stream can pair pictures after a renderer stall. Measure
// consecutive single-output deliveries as well. Allow one frame
// of cumulative jitter, without banking time from earlier fast deliveries.
// A slow source or a worker falling behind must start over.
func (r *readbackPlan) pressureSpike(l *liveLink, part readbackPart, result media.ReadbackResult, outputs uint64, queued int, gap, elapsed time.Duration, arrival time.Time) {
	previous := r.fastQueue
	r.fastQueue = 0
	age := r.recent.Sub(r.lastProof)
	priorPair := r.pairQueue
	r.pairQueue = 0
	if part == readNext {
		if result == media.ReadbackReplaced && outputs == 1 {
			r.carryReserve(l, arrival, elapsed, gap, queued, true)
		}
		// Each replacement proves two complete submissions. Require a
		// recent healthy run or two fast pairs without backlog growth.
		// The latter can rescue at most one burst per quiet window, even
		// when the ordinary pair credits continue to refill.
		if r.steady && result == media.ReadbackReplaced && outputs == 1 && queued <= readbackRegular &&
			gap > 0 && gap <= r.minAge {
			r.pairQueue = queued + 1
			if age > 0 && age < readbackProgress || priorPair >= r.pairQueue && r.recent.Sub(r.pairUsed) >= readbackQuiet {
				l.readbackSpare.Store(int64(elapsed + readbackSpike))
				r.pairUsed = r.recent
				r.pairQueue = 0
			}
		}
		r.lastProof = time.Time{}
		return
	}
	if part != readNormally || result != media.ReadbackPlain || outputs != 1 {
		r.lastProof, r.quietSince = time.Time{}, time.Time{}
		l.readbackSpare.Store(0)
		return
	}
	period := r.minAge / 2
	r.carryReserve(l, arrival, elapsed, gap, queued, false)
	if queued > 1 {
		// Two fast single outputs and a shrinking backlog can finish a
		// drain already in progress. Move its start only to this completed
		// output once, never into the future (no regrowth).
		if queued >= readbackRegular && gap > 0 && gap < period &&
			age >= readbackSpike && age < readbackSpike+readbackDrain {
			r.fastQueue = queued
			if queued < previous {
				l.readbackSpare.Store(int64(elapsed))
				r.lastProof = time.Time{}
			}
		}
		return
	}
	if r.quietSince.IsZero() || r.lag+gap > 2*period {
		r.rebound = false
		r.lag = 0
		r.quietSince = r.recent
		return
	}
	r.lag = max(0, r.lag+gap-period)
	if r.recent.Sub(r.quietSince) >= readbackQuiet {
		r.rebound = false
		r.lastProof = r.recent
		l.readbackSpare.Store(int64(elapsed + readbackSpike))
	} else if r.rebound || queued == 0 && age >= readbackSpike && age < readbackQuiet &&
		r.recent.Sub(r.quietSince) >= 6*period {
		// A transient backlog drained completely and normal throughput
		// resumed. Spend the previous proof once. A further interruption
		// must earn a new full quiet window before this can happen again.
		r.lastProof = time.Time{}
		r.rebound = true
		l.readbackSpare.Store(int64(elapsed + readbackSpike))
	}
}

// A held picture is neither output nor proof that a replacement succeeded.
// Publish progress to the receiver only after the entire drain completed.
func (r *readbackPlan) completed(l *liveLink, server proto.ServerInfo, part readbackPart, result media.ReadbackResult, outputs uint64, arrival, finished time.Time, eligible bool, queued int) readbackMerge {
	automatic := l.pressureReadback.Load()
	gap := finished.Sub(r.recent)
	quiet := eligible && part == readNormally && outputs == 1 && queued <= 1
	if l.readbackUntil.Load() == 0 || gap < 0 || !automatic && gap > readbackProgress ||
		automatic && (gap == 0 || gap >= readbackSpike+readbackOverrun) {
		if automatic {
			l.readbackSpare.Store(0)
		}
		r.lastProof = time.Time{}
		r.quietSince = time.Time{}
		r.fastQueue, r.pairQueue = 0, 0
	}
	if !quiet {
		r.quietSince = time.Time{}
		r.rebound = false
	}
	if outputs != 0 {
		r.recent = finished
	}
	// A held head has not finished the pair. Leave the last deadline
	// untouched until its successor proves progress or reports a problem.
	// The receiver consults it only after the startup FIFO has shrunk.
	if !eligible || l.started.IsZero() || result != media.ReadbackHeld && (outputs == 0 || part == readHead) {
		r.lastProof = time.Time{}
		r.fastQueue, r.pairQueue = 0, 0
		l.clearReadbackRoom()
	} else if outputs != 0 && l.checkReadbackSettings(server) {
		elapsed := finished.Sub(l.started)
		l.readbackUntil.Store(int64(elapsed + readbackProgress))
		if automatic && r.minAge > 0 && !finished.Before(r.until) {
			r.pressureSpike(l, part, result, outputs, queued, gap, elapsed, arrival)
		} else if r.proven && !finished.Before(r.until) && quiet {
			// Forced readback still requires a verified replacement.
			if r.quietSince.IsZero() {
				// The FIFO caught up. Don't carry the remainder of a
				// previously earned spike into the next burst.
				l.readbackSpare.Store(0)
				r.quietSince = finished
			} else if finished.Sub(r.quietSince) >= readbackQuiet {
				l.readbackSpare.Store(int64(elapsed + readbackSpike))
			}
		}
	} else if outputs != 0 {
		r.lastProof = time.Time{}
		r.quietSince = time.Time{}
		r.fastQueue, r.pairQueue = 0, 0
	}
	if part == readNext {
		r.proven = result == media.ReadbackReplaced && outputs == 1
		if !r.proven {
			// An ambiguous or delayed successor cannot prove capacity
			// to clear a longer backlog, even if a prior pair did.
			l.readbackSpare.Store(0)
		}
	}
	if part == readNext && r.proven {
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
		l.clearReadbackRoom()
		return false
	}
	if !l.presenter.mu.TryLock() {
		return false
	}
	defer l.presenter.mu.Unlock()
	stable := l.presenter.stableStreamLocked(server)
	if l.pressureReadback.Load() {
		stable = stable && !l.presenter.closed && !l.presenter.minimized &&
			l.presenter.model.quality.authorized && len(l.presenter.displayRequests) == 0
	}
	if !stable {
		l.clearReadbackRoom()
	}
	return stable
}

func (p *livePresenter) stableStreamLocked(server proto.ServerInfo) bool {
	q := &p.model.quality
	// Use the handshake cadence only until the host advertises a change.
	// A new size or pending target invalidates the queue-age calculation.
	return !p.model.displayBusy && !p.model.ended &&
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

// Only the negotiated envelope may identify non-AVC pictures. This is
// a quick candidate check, not output evidence: native code independently
// checks all HEVC slices or the split AV1 header/tile layout and both MFT stamps.
func readbackPairID(codec byte, data []byte) int {
	if codec == 0 {
		return desktopcore.AVCReadbackPPS(data)
	}
	format, key, raw := proto.UnpackVideo(data)
	if format != codec || key {
		return -1
	}
	if codec == proto.HEVC {
		// The low-delay NVENC stream starts with a TRAIL_R P slice
		// (layer zero, temporal_id_plus1=1, PPS zero).
		if len(raw) >= 18 && raw[0] == 0 && raw[1] == 0 && raw[2] == 0 && raw[3] == 1 &&
			raw[4] == 2 && raw[5] == 1 && raw[6]&0xf8 == 0xd0 {
			return 0
		}
		return -1
	}
	if codec == proto.AV1 {
		if len(raw) > 5 && raw[0] == 0x12 && raw[1] == 0 && raw[2] == 0x1a &&
			raw[3] >= 24 && raw[3] < 128 && raw[4]&0xf0 == 0x30 {
			tile := 4 + int(raw[3])
			if len(raw) >= tile+26 && raw[tile] == 0x22 {
				return 0
			}
		}
	}
	return -1
}

// Peek by consuming at most one unit already in the FIFO. The producer can
// empty it during an IDR. Never wait for the next frame; every removed unit
// still runs through the ordinary ordering, recovery and codec checks.
func (r *readbackPlan) dispatch(now time.Time, u sessionAccessUnit, q <-chan sessionAccessUnit, requests liveKeyframeBudget, codec byte, decode func(sessionAccessUnit, readbackPart) error) error {
	cold := now.Before(r.until)
	modern := r.pressurePairs && !cold && (codec == proto.AV1 || codec == proto.HEVC)
	if (codec == 0 || codec == proto.AV1 && cold || modern) && r.admit(now, u, len(q), requests) {
		pps := readbackPairID(codec, u.data)
		if pps < 0 {
			return decode(u, readNormally)
		}
		select {
		case v, ok := <-q:
			if !ok {
				break
			}
			head, next := readNormally, readNormally
			if v.id == u.id+1 && !v.queuedAt.Before(u.queuedAt) && !v.queuedAt.After(now) && !v.reordered && v.held == 0 && pps == readbackPairID(codec, v.data) {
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
