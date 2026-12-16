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

func (q *liveQualityState) beginSource(id uint32, index, w, h int) {
	q.sourceID, q.lastDisplay = id, index+1
	q.displaySwitched, q.peerHz = true, 0
	q.negWidth, q.negHeight = w, h
	// Keep link pressure and cooldown, not the previous screen's ceiling.
	a := &q.adaptive
	a.topFPS, a.topRate, a.good, a.initialRelay = q.appliedFPS, q.applied, 0, false
	a.displayBad, a.displayHold, a.displayRetry = 0, time.Time{}, presentationRetry{}
	if !q.window.due.IsZero() || q.probeStarted || q.window.failures != 0 {
		q.probeReady = false
	}
	q.window = qualityWindowProbe{epoch: q.window.epoch + 1, managed: true}
	if q.automatic {
		q.autoDone, q.autoReason = true, "已切换显示屏，沿用被控端"
	}
}

func (m *liveSessionModel) commitSource(id uint32, w, h int) {
	q := &m.quality
	q.beginSource(id, m.displayIndex, w, h)
	if r := q.pendingSource; id != 0 && r.id == id && r.display == uint32(q.lastDisplay) {
		m.applySource(r)
	}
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
		if q.sourceID == 0 || q.displaySwitched {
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
	} else if m.displayBusy {
		q.pendingSource = r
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
	q.peerHz = r.hz
	if qualityRefreshTier(r.hz) < 0 {
		q.peerHz = 0
		return
	}
	if !q.displaySwitched {
		return
	}
	q.displaySwitched = false
	// Manual selections and viewing sessions must never become automatic.
	if q.automatic && q.authorized && q.autoDone {
		q.window.retarget, q.window.newSource = true, true
		if !q.probeReady && q.window.due.IsZero() {
			q.window.due = time.Now()
		}
	}
}
