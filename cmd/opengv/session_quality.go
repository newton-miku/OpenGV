package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"time"

	"opengv/internal/desktopcore"
	"opengv/internal/desktopui"
	"opengv/internal/mediapref"
	"opengv/internal/proto"
)

const liveQualityTimeout = 8 * time.Second

const (
	policyBalanced  = "Balanced"
	policyFrameRate = "FrameRate"
	policyQuality   = "Quality"
)

type liveQualityState struct {
	adaptive                 adaptiveQuality
	policy                   string // session only; the zero value behaves as Balanced
	authorized               bool   // set only after the control-session handshake succeeds
	supported                bool
	settings                 bool  // host accepts frame rate and color in one request
	desiredKbps, desiredFPS  int32 // manual intent or a connection-local recommendation, not application
	selected, applied        int32 // confirmed control selection and latest advertised encoder target
	fps, appliedFPS          int32 // fps=0 keeps the follow-host selection; appliedFPS=0 is unknown
	color, appliedCol        uint32
	relayPolicy              int32 // authorized desktop peer's broker policy, independent of route
	savedPending             bool  // consumed on first enqueue, never on a capability/metric alone
	automatic, autoDone      bool  // connection-local; never written to preferences
	window                   qualityWindowProbe
	probeStarted, probeReady bool
	localHz, peerHz          uint32
	peerMaxFPS               int32  // declared cadence ceiling; zero keeps the legacy 144 limit
	negWidth, negHeight      int    // selected source at handshake or a matching display commit
	lastDisplay              int    // one-based; zero before first pixels
	displaySwitched          bool   // different physical display, mode not yet confirmed
	sourceID                 uint32 // committed V1 request; old reports cannot describe its mode
	pendingSource            qualitySourceReport
	autoReason               string
	initialInFlight          bool // initial request in flight may yield to a manual click
	deferredManual           *liveQualityIntent
	legacyCombo              bool // current V1 bitrate request is a downgrade of combined settings
	nextID                   uint32
	pending                  proto.QualityChange
	pendingSettings          proto.QualitySettings
	deadline                 time.Time
	notice                   string
	ceilingNote              string // explains a request reduced to the peer's own ceiling
}

// busy reports a request of either shape awaiting its matching reply.
func (q *liveQualityState) busy() bool { return q.pending.ID != 0 || q.pendingSettings.ID != 0 }

// clampFPS uses the same hard limit and display tolerance as the panel.
func (q *liveQualityState) clampFPS(fps int32) int32 {
	return desktopcore.ClampQualityFPS(fps, q.peerMaxFPS, q.peerHz)
}

// qualityCeilingNotice explains a locally reduced cadence instead of letting the
// confirmation imply the peer delivered the requested rate.
func qualityCeilingNotice(fps int32, peerHz uint32) string {
	if peerHz > 0 && uint32(fps) == peerHz {
		return fmt.Sprintf("被控端显示器最高 %d Hz，已按 %d fps 请求", peerHz, fps)
	}
	return fmt.Sprintf("被控端最高支持 %d fps，已按该值请求", fps)
}

// Read the controller’s preference before dialing; viewing sessions never read it.
// A corrupt/future preference has neither mode and stays untouched.
func (p *livePresenter) prepareSessionQuality(viewOnly bool, read func() (mediapref.StreamQuality, bool, bool)) {
	if viewOnly {
		return
	}
	value, automatic, manual := read()
	if automatic == manual || manual && !value.Valid() {
		return
	}
	p.update(func(m *liveSessionModel) {
		q := &m.quality
		if m.ended || q.desiredKbps != 0 || q.automatic {
			return
		}
		if manual {
			q.desiredKbps, q.desiredFPS, q.savedPending = value.Kbps, value.FPS, true
		} else {
			q.automatic, q.autoReason = true, "等待所选屏幕的首帧"
		}
		p.tryInitialQualityLocked()
	})
}

func (p *livePresenter) automaticQualityAllowedLocked() bool {
	m, q := &p.model, &p.model.quality
	return !p.closed && !m.ended && m.videoReady && !m.displayBusy && m.stream.pending == 0 &&
		q.authorized && q.supported && q.settings && p.settingsRequests != nil &&
		!q.busy() && !q.savedPending && q.deferredManual == nil
}

// A policy change affects the next adaptation, not the current encoder target.
// Only leaving manual mode starts a new recommendation. The confirmed settings
// and any completed window reading belong to this connection, not to the policy.
func (p *livePresenter) requestAutomaticQuality(policy string) bool {
	if policy != policyBalanced && policy != policyFrameRate && policy != policyQuality {
		return false
	}
	p.mu.Lock()
	if !p.automaticQualityAllowedLocked() {
		p.mu.Unlock()
		return false
	}
	q := &p.model.quality
	if !q.automatic || q.policy != policy {
		p.model.stream.resetSamples()
	}
	q.policy = policy
	resume := !q.automatic
	if resume {
		q.automatic, q.autoDone = true, false
		q.adaptive = adaptiveQuality{}
		if !q.window.due.IsZero() || p.minimized {
			q.probeReady = false // the last reading predates a window event
		}
		q.window.retarget, q.window.managed, q.window.newSource = false, false, false
		q.desiredKbps, q.desiredFPS, q.notice = 0, 0, ""
		p.tryInitialQualityLocked()
	}
	probe := resume && !q.probeReady && !q.probeStarted
	p.afterChangeLocked()
	if probe {
		p.scheduleWindowProbe()
	}
	return true
}

// Untagged hosts cannot establish the new mode even if two displays
// have identical dimensions. Guard before any manual or automatic request.
func (q *liveQualityState) observeDisplay(index, w, h int) {
	if q.lastDisplay != 0 && q.lastDisplay != index+1 {
		q.beginSource(0, index, w, h, false)
	}
	q.lastDisplay = index + 1
	if q.displaySwitched || w != q.negWidth || h != q.negHeight {
		q.peerHz = 0
	}
}

func (p *livePresenter) initialEvidence() initialQualityEvidence {
	m, q := &p.model, &p.model.quality
	return initialQualityEvidence{w: p.frameW, h: p.frameH, route: classifyInitialQualityRoute(m.conn),
		encoder: m.conn.Codec, peerMaxFPS: q.peerMaxFPS, localHz: q.localHz, peerHz: q.peerHz, activeKbps: q.applied, activeFPS: q.appliedFPS, relayCap: q.relayPolicy}
}

// Called on first pixels, capability/route changes and settlement. A startup
// request is consumed once, never re-armed by an ACK, timeout or stats tick.
func (p *livePresenter) tryInitialQualityLocked() {
	m, q := &p.model, &p.model.quality
	if p.closed || m.ended || !q.authorized || !m.videoReady {
		return
	}
	q.observeDisplay(m.displayIndex, p.frameW, p.frameH)
	if q.busy() || m.displayBusy || m.stream.pending != 0 {
		return
	}
	if d := q.deferredManual; d != nil {
		if p.queueQualityLocked(d.kbps, d.fps, d.color, d.combined) {
			q.deferredManual = nil
		}
		return
	}
	if q.savedPending {
		if p.queueQualityLocked(q.desiredKbps, q.desiredFPS, q.color, true) {
			q.initialInFlight = true
		}
		return
	}
	if !q.automatic || q.autoDone || p.minimized {
		return
	}
	if !q.supported || !q.settings {
		q.autoReason = "对端尚未声明完整画质调节，沿用被控端"
		return
	}
	if !q.probeReady {
		q.autoReason = "正在确认会话窗口所在屏幕"
		return
	}
	e := p.initialEvidence()
	c := recommendInitialQuality(e)
	q.autoReason = c.reason
	if !c.done {
		return // missing evidence: a later capability or route can complete it
	}
	q.adaptive.initialRelay = e.route == qualityRelay && c.kbps != 0
	if c.kbps == 0 || c.kbps == q.applied && c.fps == q.appliedFPS {
		// No change required. Keep the confirmed selection and avoid reopening the encoder.
		q.autoDone = true
		if c.kbps != 0 {
			q.autoReason += "；与当前编码目标一致"
		}
		return
	}
	if p.queueQualityLocked(c.kbps, c.fps, q.color, true) {
		q.autoDone, q.initialInFlight = true, true
	}
}

type liveQualityIntent struct {
	kbps, fps int32
	color     uint32
	combined  bool
}

func (p *livePresenter) requestSettings(kbps, fps int32, color uint32) bool {
	p.mu.Lock()
	if !p.manualQualityLocked(kbps, fps, color, true) {
		p.mu.Unlock()
		return false
	}
	p.afterChangeLocked()
	return true
}

func (p *livePresenter) requestQuality(kbps int32) bool {
	p.mu.Lock()
	q := &p.model.quality
	if !p.manualQualityLocked(kbps, q.desiredFPS, q.color, false) {
		p.mu.Unlock()
		return false
	}
	p.afterChangeLocked()
	return true
}

// A UI event can race the first recommendation or a restored preference. Keep
// one latest manual intent behind that request; never send two concurrent encoder
// transactions or mistake an old response for the user’s new selection.
func (p *livePresenter) manualQualityLocked(kbps, fps int32, color uint32, combined bool) bool {
	m, q := &p.model, &p.model.quality
	if m.displayBusy || m.stream.pending != 0 {
		return false // the visible frame and limits still belong to the old stream
	}
	if q.initialInFlight && q.busy() {
		if p.closed || m.ended || !q.authorized || !m.videoReady || !q.supported ||
			!proto.ValidQualityKbps(uint32(kbps)) || !proto.ValidQualityFPS(uint32(fps)) || !proto.ValidQualityColor(color) {
			return false
		}
		q.deferredManual = &liveQualityIntent{kbps: kbps, fps: fps, color: color, combined: combined}
		q.desiredKbps, q.desiredFPS = kbps, fps
	} else if !p.queueQualityLocked(kbps, fps, color, combined) {
		return false
	}
	q.automatic, q.autoReason = false, ""
	q.window.candidate = 0
	return true
}

// Keep both request shapes behind one admission gate. The host alone commits
// the actual bitrate, cadence and color; queuing here updates only the intent.
func (p *livePresenter) queueQualityLocked(kbps, fps int32, color uint32, combined bool) bool {
	m := &p.model
	q := &m.quality
	if p.closed || m.ended || m.displayBusy || m.stream.pending != 0 || !q.authorized || !m.videoReady || !q.supported || q.busy() ||
		!proto.ValidQualityKbps(uint32(kbps)) || !proto.ValidQualityFPS(uint32(fps)) || !proto.ValidQualityColor(color) {
		return false
	}
	// A valid but undeliverable cadence is reduced here, never sent as-is: the
	// peer clamps too, and the confirmation still carries what really applied.
	requestedFPS := fps
	fps = q.clampFPS(fps)
	if !proto.ValidQualityFPS(uint32(fps)) {
		return false
	}
	if fps < requestedFPS {
		q.ceilingNote = qualityCeilingNotice(fps, q.peerHz)
	} else {
		q.ceilingNote = ""
	}
	id := q.nextID + 1
	if id == 0 {
		id = 1
	}
	if combined && q.settings {
		req := proto.QualitySettings{ID: id, Kbps: uint32(kbps), FPS: uint32(fps), Color: color}
		select {
		case p.settingsRequests <- req:
			q.pendingSettings = req
		default:
			return false
		}
	} else {
		req := proto.QualityChange{ID: id, Kbps: uint32(kbps)}
		select {
		case p.qualityRequests <- req:
			q.pending = req
			q.legacyCombo = combined
		default:
			return false
		}
	}
	q.nextID, q.notice, q.savedPending = id, "", false
	q.desiredKbps, q.desiredFPS = kbps, fps
	// The reply can arrive before the next heartbeat. Do not count
	// evidence gathered under the old target toward a size change.
	m.stream.resetSamples()
	return true
}

func (q *liveQualityState) settle(notice string) {
	q.window.adjusting = false
	q.pending, q.pendingSettings, q.deadline, q.notice = proto.QualityChange{}, proto.QualitySettings{}, time.Time{}, notice
	q.legacyCombo, q.initialInFlight, q.ceilingNote = false, false, ""
}

// A valid encoder result may lower the requested target. It does not explain
// why: hardware, adaptation and server policy are distinct from ICE route facts.
func qualityResultNotice(applied, requested uint32) string {
	if applied < requested {
		return "被控端已下调目标码率"
	}
	return ""
}

func appendQualityNotice(notice, detail string) string {
	if notice == "" {
		return detail
	}
	return notice + "；" + detail
}

func (q *liveQualityState) acceptSettings(result proto.QualitySettings) {
	q.expire(time.Now()) // An ACK between the deadline and the next stats tick is already stale.
	want := q.pendingSettings
	if want.ID == 0 || result.ID != want.ID {
		return
	}
	if !proto.ValidQualityKbps(result.Kbps) || result.Kbps > want.Kbps ||
		!proto.ValidQualityFPS(result.FPS) || (want.FPS != 0 && result.FPS == 0) || !proto.ValidQualityColor(result.Color) {
		q.settle("被控端未确认所选画质，可重试")
		return
	}
	q.selected, q.applied = int32(result.Kbps), int32(result.Kbps)
	notice := qualityResultNotice(result.Kbps, want.Kbps)
	// Only a matching, applied target establishes a host ceiling.
	// A lost reply or a busy encoder must not turn a temporary relay cap
	// into a permanent limit on the next direct route.
	if q.window.adjusting && q.automatic && q.window.managed {
		if result.FPS < want.FPS {
			q.adaptive.topFPS = min(q.adaptive.topFPS, int32(result.FPS))
		}
		if result.Kbps < want.Kbps {
			q.adaptive.topRate = min(q.adaptive.topRate, int32(result.Kbps))
		}
	}
	// FPS=0 in an old keep-current reply supplies no new cadence evidence.
	if result.FPS != 0 {
		q.appliedFPS = int32(result.FPS)
	}
	q.fps = 0 // Keep the follow-host UI selection even when the new host returns its cadence.
	if want.FPS != 0 {
		q.fps = int32(result.FPS)
		if result.FPS != want.FPS {
			notice = appendQualityNotice(notice, "帧率已按被控端支持的值应用")
		} else if q.ceilingNote != "" {
			notice = appendQualityNotice(notice, q.ceilingNote)
		}
	}
	q.color, q.appliedCol = result.Color, result.Color
	if want.Color != result.Color {
		colorNotice := "已按被控端支持的色彩模式应用"
		if result.Color == proto.QualityColorStandard {
			colorNotice = "当前编码链路为 8 位 NV12，真彩与 HDR 未启用"
		}
		notice = appendQualityNotice(notice, colorNotice)
	}
	q.settle(notice)
}

func (q *liveQualityState) accept(result proto.QualityChange) {
	q.expire(time.Now())
	want := q.pending
	if want.ID == 0 || result.ID != want.ID {
		return
	}
	if !proto.ValidQualityKbps(result.Kbps) || result.Kbps > want.Kbps {
		q.settle("被控端未确认所选画质，可重试")
		return
	}
	q.selected, q.applied = int32(result.Kbps), int32(result.Kbps)
	notice := qualityResultNotice(result.Kbps, want.Kbps)
	if q.legacyCombo {
		notice = appendQualityNotice(notice, "此版本仅支持码率调节，帧率和色彩保持原设置")
	}
	q.settle(notice)
}

func (q *liveQualityState) expire(now time.Time) {
	if !q.deadline.IsZero() && !now.Before(q.deadline) {
		q.settle("未收到画质回执，可重试")
	}
}

func (l *liveLink) applySettingsResult(b []byte) error {
	result, err := proto.ParseQualitySettings(b)
	if err != nil {
		return err
	}
	l.presenter.update(func(m *liveSessionModel) {
		if !m.ended {
			m.quality.acceptSettings(result)
			l.presenter.tryInitialQualityLocked()
		}
	})
	return nil
}

func (l *liveLink) sendQualityRequests(ctx context.Context) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case req := <-l.presenter.settingsRequests:
			if ctx.Err() != nil {
				return nil
			}
			err := l.send(proto.CtrlQualitySettings, req.Marshal())
			l.presenter.update(func(m *liveSessionModel) {
				q := &m.quality
				if q.pendingSettings.ID != req.ID {
					return
				}
				if err != nil {
					q.settle("发送画质请求失败，可重试")
					l.presenter.tryInitialQualityLocked()
					return
				}
				q.deadline = time.Now().Add(liveQualityTimeout)
			})
		case req := <-l.presenter.qualityRequests:
			if ctx.Err() != nil {
				return nil
			}
			err := l.send(proto.CtrlQualityRequest, req.Marshal())
			l.presenter.update(func(m *liveSessionModel) {
				q := &m.quality
				if q.pending.ID != req.ID {
					return
				} // synchronous reply may have arrived already
				if err != nil {
					q.settle("发送画质请求失败，可重试")
					l.presenter.tryInitialQualityLocked()
					return
				}
				q.deadline = time.Now().Add(liveQualityTimeout)
			})
		}
	}
}

func (l *liveLink) applyQualityResult(b []byte) error {
	result, err := proto.ParseQualityChange(b)
	if err != nil {
		return err
	}
	l.presenter.update(func(m *liveSessionModel) {
		if !m.ended {
			m.quality.accept(result)
			l.presenter.tryInitialQualityLocked()
		}
	})
	return nil
}

// Project separately: latest user intent, confirmed UI selections, encoder
// targets, and the broker ceiling on a locally observed relay. Receive bitrate
// and decoded/submitted FPS remain exclusively in SessionStats.
func (m *liveSessionModel) projectQuality(s *desktopui.Session, viewOnly bool) {
	q := &m.quality
	s.AdaptationPolicy = policyBalanced
	if q.policy == policyFrameRate || q.policy == policyQuality {
		s.AdaptationPolicy = q.policy
	}
	s.QualityAutomatic = q.automatic && !viewOnly
	s.QualityAutoReason, s.LocalDisplayHz = "", 0
	if s.QualityAutomatic {
		s.QualityAutoReason = q.autoReason
		if q.probeReady && !m.ended && !m.displayBusy && !q.displaySwitched && q.authorized {
			switch {
			case q.window.failures > 0:
				s.QualityAutoReason = "暂时无法确认本机屏幕刷新率，沿用保守档位或上次确认值"
			case !q.window.due.IsZero() || q.probeStarted:
				s.QualityAutoReason = "正在确认会话窗口所在屏幕"
			default:
				s.LocalDisplayHz = q.localHz
				if q.window.retarget {
					s.QualityAutoReason = fmt.Sprintf("本机屏幕 %d Hz，按当前线路和设备能力调整", q.localHz)
				}
			}
		}
	}
	s.QualityControl = q.authorized && q.supported && m.videoReady && !m.ended && !viewOnly
	s.QualitySettings = s.QualityControl && q.settings
	s.QualityBusy, s.QualityNotice = (q.busy() || m.stream.pending != 0) && !m.ended, q.notice
	s.QualityKbps, s.QualityFPS, s.QualityColor = q.selected, q.fps, q.color
	s.QualityDesiredKbps, s.QualityDesiredFPS = q.desiredKbps, q.desiredFPS
	s.QualityAppliedKbps, s.QualityAppliedFPS = q.applied, q.appliedFPS
	s.HostMaxFPS, s.HostDisplayHz = q.peerMaxFPS, q.peerHz
	s.HostWidth, s.HostHeight = int32(q.negWidth), int32(q.negHeight)
	s.RelayMaxKbps = 0
	// setAccountDesktopRoute sets this transport only for a confirmed,
	// consistent nominated pair with at least one TURN candidate.
	if !m.ended && m.conn.Transport == "UDP relay" && m.conn.ICEPair != "" {
		s.RelayMaxKbps = q.relayPolicy
	}
}

// LAN can adapt its encoder target below the selected preset. Its legacy
// telemetry does not settle a request or change the selected preset.
func (l *liveLink) noteBitrate(b []byte) {
	if len(b) != 4 {
		return
	}
	rate := binary.LittleEndian.Uint32(b)
	if proto.ValidQualityKbps(rate) {
		l.presenter.update(func(m *liveSessionModel) { m.quality.applied = int32(rate) })
	}
}
