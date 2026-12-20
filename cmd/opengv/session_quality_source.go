package main

import (
	"time"

	"opengv/internal/ident"
	"opengv/internal/proto"
)

// Only this small part of a peer report belongs to a particular capture.
// The control stream can outrun decoding, so hold at most one new report
// until the decoder commits the matching switch ID, index and dimensions.
type qualitySourceReport struct {
	id, display   uint32 // nonzero V1 switch ID and one-based display
	hz, fps, kbps uint32
	encoder       string
}

func (q *liveQualityState) beginSource(id uint32, index, w, h int, resize bool) {
	q.sourceID, q.lastDisplay = id, index+1
	q.negWidth, q.negHeight = w, h
	// Never mix old decode/load windows with the new source. Preserve the
	// route and cooldown, but not a partial cut or recovery streak.
	a := &q.adaptive
	if !resize {
		q.peerHz = 0
		a.topFPS, a.topRate, a.initialRelay = q.appliedFPS, q.applied, false
	}
	*a = adaptiveQuality{route: a.route, next: a.next, topFPS: a.topFPS, topRate: a.topRate, initialRelay: a.initialRelay}
	// A new encoder boundary does not invalidate the same monitor's
	// refresh mode. Never wait forever for an optional follow-up report.
	q.displaySwitched = !resize
	if !q.window.due.IsZero() || q.probeStarted || q.window.failures != 0 {
		q.probeReady = false
	}
	q.window = qualityWindowProbe{epoch: q.window.epoch + 1, managed: true}
	if q.automatic {
		if resize {
			q.autoReason = "按当前传输分辨率重新评估画质"
			q.retargetSource()
		} else {
			q.autoDone, q.autoReason = true, "已切换显示屏，沿用被控端"
		}
	}
}

func (m *liveSessionModel) commitSource(id uint32, w, h int) {
	q := &m.quality
	q.beginSource(id, m.displayIndex, w, h, m.stream.pending != 0)
	if r := q.pendingSource; id != 0 && r.id == id && r.display == uint32(q.lastDisplay) {
		m.applySource(r)
	}
	q.pendingSource = qualitySourceReport{}
}

func (m *liveSessionModel) observeSource(pi ident.PeerInfo) {
	q := &m.quality
	r := qualitySourceReport{
		id: pi.DisplaySwitchID, display: pi.CaptureDisplay, hz: pi.DisplayRefreshHz,
		fps: pi.ActiveVideoFPS, kbps: pi.ActiveVideoKbps, encoder: livePeerText(pi.Encoder, 80),
	}
	if r.id == 0 && r.display == 0 {
		// Older hosts can still report their live bitrate and cadence.
		// Untagged refresh modes, however, are only valid before switching.
		if q.sourceID == 0 || q.displaySwitched && !m.stream.enabled {
			m.applySource(r)
		}
		return
	}
	if !m.displaySwitchV1 || r.id == 0 || r.display == 0 || uint64(r.display) > uint64(len(m.displays)) {
		return
	}
	if r.id == q.sourceID {
		if r.display == uint32(m.displayIndex+1) {
			m.applySource(r)
		}
	} else if m.displayBusy || m.stream.pending != 0 && r.display == uint32(m.displayIndex+1) {
		// A stream-only change deliberately keeps displayBusy false so
		// held input remains live. It still has a new capture/report ID.
		// A delayed report must not evict a newer one waiting for pixels.
		if (q.sourceID == 0 || int32(r.id-q.sourceID) > 0) &&
			(q.pendingSource.id == 0 || int32(r.id-q.pendingSource.id) >= 0) {
			q.pendingSource = r
		}
	}
}

func (m *liveSessionModel) applySource(r qualitySourceReport) {
	q := &m.quality
	if proto.ValidQualityKbps(r.kbps) {
		q.applied = int32(r.kbps)
	}
	if r.fps != 0 && proto.ValidQualityFPS(r.fps) {
		q.appliedFPS = int32(r.fps)
	}
	if r.encoder != "" {
		m.conn.Codec = r.encoder
	}
	if q.displaySwitched && r.id == 0 {
		return
	}
	tier := qualityRefreshTier(r.hz)
	if tier < 0 {
		if r.id == 0 {
			q.peerHz = 0
		}
		return
	}
	changed := tier != qualityRefreshTier(q.peerHz)
	q.peerHz = r.hz
	if q.displaySwitched || r.id != 0 && changed {
		q.displaySwitched = false
		q.retargetSource()
	}
}

func (q *liveQualityState) retargetSource() {
	// Manual selections and viewing sessions must never become automatic.
	if q.automatic && q.authorized && q.autoDone && q.peerHz != 0 {
		q.window.retarget, q.window.newSource = true, true
		if !q.probeReady && q.window.due.IsZero() {
			q.window.due = time.Now()
		}
	}
}
