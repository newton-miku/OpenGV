package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"opengv/internal/desktopcore"
	"opengv/internal/desktopui"
	"opengv/internal/ident"
	"opengv/internal/media"
	"opengv/internal/nat"
	"opengv/internal/power"
	"opengv/internal/proto"
	"opengv/internal/streamhud"
)

// Only an admitted account desktop whose media startup clock expires uses this
// result. ICE, authorization, early disconnect and local cancellation are distinct.
var errDesktopFirstFrameTimeout = errors.New("等待首帧超时，请检查对端屏幕采集和网络。")

// Each live window runs in its own process because the native decoder and
// renderer are process-wide. The worker never calls UI code synchronously.
func runLiveSession(parent context.Context, addr, password string, watchOnly bool, p *livePresenter, input *liveInputQueue) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	dialer := net.Dialer{Timeout: 8 * time.Second}
	ctrl, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("连接设备：%w", err)
	}
	defer ctrl.Close()
	stopClose := context.AfterFunc(ctx, func() { _ = ctrl.Close() })
	defer stopClose()
	self := ident.SelfPeer()
	self.DisplaySwitchV1 = true
	if !watchOnly {
		self.DesktopCodecsV1 = media.DesktopDecoderMask()
	}
	self.SmartMouseV1 = !watchOnly && input != nil
	self.MediaBindingV1 = true
	self.AppWindowsV1 = !watchOnly && p.apps != nil
	identity, err := json.Marshal(self)
	if err != nil {
		return fmt.Errorf("读取本机设备信息：%w", err)
	}
	neg, err := negotiateSession(ctrl, password, identity, watchOnly, func() {
		p.update(func(m *liveSessionModel) { m.status = "等待被控端确认…" })
	})
	if err != nil {
		return err
	}

	video, err := dialSessionUDP(ctrl.RemoteAddr(), neg.server.VideoPort)
	if err != nil {
		return fmt.Errorf("打开视频通道：%w", err)
	}
	defer video.Close()
	audio, err := dialSessionUDP(ctrl.RemoteAddr(), neg.server.AudioPort)
	if err != nil {
		return fmt.Errorf("打开音频通道：%w", err)
	}
	defer audio.Close()

	link := &liveLink{codecMask: self.DesktopCodecsV1, ctrl: ctrl, presenter: p, input: input, watchOnly: watchOnly}
	// A new LAN receiver advertises its permission scope just after codec
	// negotiation. Never forward a local copy before that first peer report.
	link.blockClipboard.Store(true)
	p.setControl(link.send)
	p.setToolControl(link.sendTool)
	return link.play(ctx, neg, directSessionConnection(ctrl.RemoteAddr()),
		func() { _ = ctrl.Close(); _ = video.Close(); _ = audio.Close() },
		func(ctx context.Context, first <-chan struct{}) error {
			return punchSessionMedia(ctx, video, audio, neg.mediaBinding, first)
		},
		datagramReader(video), datagramReader(audio))
}

// play shares the decoder and presentation without sharing LAN framing or admission.
func (l *liveLink) play(parent context.Context, neg sessionNegotiated, conn desktopui.SessionConnection, closeTransport func(),
	register func(context.Context, <-chan struct{}) error, video, audio sessionPacketReader) error {
	ctx, cancel := context.WithCancel(parent)
	l.started, l.displayCount, l.initialDisplay = time.Now(), len(neg.displays), neg.displayIndex
	l.displayResults = make(chan proto.DisplaySwitchResult, 2)
	if l.watchOnly {
		l.input = nil
	}
	l.presenter.update(func(m *liveSessionModel) {
		if name := livePeerText(neg.peerName, 96); name != "" {
			m.peerName = name
		}
		m.displays = liveDisplayNames(neg.displays)
		m.displayIndex, m.displayName = neg.displayIndex, m.displays[neg.displayIndex]
		m.quality.authorized = !l.watchOnly && !l.videoOnly // play is entered only after admission
		m.quality.negWidth, m.quality.negHeight = int(neg.server.Width), int(neg.server.Height)
		if rate := neg.server.BitrateKbps; proto.ValidQualityKbps(rate) {
			m.quality.selected, m.quality.applied = int32(rate), int32(rate)
		}
		if fps := neg.server.FPS; fps != 0 && proto.ValidQualityFPS(fps) {
			m.quality.appliedFPS = int32(fps)
		}
		m.conn = conn
		m.conn.Codec = "H.264"
		m.conn.DecoderPath = "pending"
		m.status = "已获授权，等待首帧…"
	})
	units := make(chan sessionAccessUnit, 3)
	first := make(chan struct{})
	failed := make(chan error, 1)
	var workers sync.WaitGroup
	start := func(run func() error) {
		workers.Go(func() {
			if err := run(); err != nil && ctx.Err() == nil {
				select {
				case failed <- err:
				default:
				}
			}
		})
	}
	// Wake the blocking LAN reads before joining. No worker waits for the UI.
	defer func() { cancel(); closeTransport(); workers.Wait() }()
	if l.desktop != nil {
		l.desktopCtx = ctx
		start(func() error { return l.readDesktopControl(ctx) })
	} else {
		start(l.readControl)
		if !l.watchOnly && !l.videoOnly && l.presenter.apps != nil {
			start(func() error { return l.runAppWindows(ctx) })
		}
	}
	if !l.watchOnly && !l.videoOnly && l.presenter.qualityRequests != nil {
		start(func() error { return l.sendQualityRequests(ctx) })
	}
	if l.input != nil {
		start(func() error { return l.input.run(ctx, l) })
	}
	start(func() error { return l.syncClipboard(ctx) })
	start(func() error { return l.sample(ctx, units) })
	if register != nil {
		start(func() error { return register(ctx, first) })
	}
	start(func() error { return l.readVideo(ctx, video, units) })
	start(func() error { return l.decodeVideo(ctx, neg.server, units, first) })
	start(func() error { playSessionAudio(ctx, audio, l.presenter); return nil })

	startup := time.NewTimer(18 * time.Second)
	defer startup.Stop()
	firstFrame, deadline := (<-chan struct{})(first), startup.C
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-failed:
			return err
		case <-firstFrame:
			startup.Stop()
			firstFrame, deadline = nil, nil
		case <-deadline:
			if err := ctx.Err(); err != nil {
				return err
			}
			select {
			case <-first: // The decoder may have completed as the timer fired.
				firstFrame, deadline = nil, nil
				continue
			default:
			}
			if l.desktop != nil {
				return errDesktopFirstFrameTimeout
			}
			return fmt.Errorf("等待远端画面超时，请检查对方的屏幕采集和网络")
		}
	}
}

func dialSessionUDP(peer net.Addr, port uint32) (*net.UDPConn, error) {
	addr, err := sessionMediaAddr(peer, port)
	if err != nil {
		return nil, err
	}
	conn, err := net.DialUDP("udp", nil, addr)
	if err == nil {
		_ = conn.SetReadBuffer(8 << 20)
	}
	return conn, err
}

func punchSessionMedia(ctx context.Context, video, audio *net.UDPConn, binding proto.MediaBinding, first <-chan struct{}) error {
	// Retransmit endpoint registration until the first frame or the deadline.
	v, a := binding.Punch(proto.PunchVideo), binding.Punch(proto.PunchAudio)
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	until := time.NewTimer(11 * time.Second)
	defer until.Stop()
	for {
		if _, err := video.Write(v); err != nil {
			return fmt.Errorf("请求视频流：%w", err)
		}
		if _, err := audio.Write(a); err != nil {
			return fmt.Errorf("请求音频流：%w", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-first:
			return nil
		case <-until.C:
			return nil // first-frame timeout supplies the user-visible error
		case <-tick.C:
		}
	}
}

type liveLink struct {
	receiver                     desktopcore.Receiver
	queueDrops, decodeNS         atomic.Uint64
	openModern                   func(int, int, int, bool, byte) (liveVideoDecoder, error)
	codecMask                    byte
	ctrl                         net.Conn
	desktop                      nat.DesktopLink
	desktopCtx                   context.Context
	presenter                    *livePresenter
	input                        *liveInputQueue
	watchOnly                    bool
	videoOnly                    bool // Account viewing has no application control channel, even for pings.
	started                      time.Time
	displayCount, initialDisplay int
	displayResults               chan proto.DisplaySwitchResult
	writeMu                      sync.Mutex
	blockClipboard               atomic.Bool
	clipMu                       sync.Mutex
	clipText                     string
	// punch is the controller half of -desktop-punch; nil keeps ICE only.
	punch                           *desktopPunch
	pingMu                          sync.Mutex
	pendingPing, lastPong           time.Time
	rtt                             time.Duration
	bytes, completed, lost, decoded atomic.Uint64
}

func (l *liveLink) send(typ uint32, data []byte) error {
	if l.videoOnly {
		return fmt.Errorf("只读视频链路没有控制通道：%d", typ)
	}
	if l.watchOnly && !proto.WatchClientControl(typ) {
		return fmt.Errorf("仅观看会话不支持发送控制消息 %d", typ)
	}
	l.writeMu.Lock()
	defer l.writeMu.Unlock()
	if l.desktop != nil {
		return l.desktop.WriteControl(l.desktopCtx, typ, data)
	}
	if err := l.ctrl.SetWriteDeadline(time.Now().Add(2 * time.Second)); err != nil {
		return err
	}
	if err := proto.WriteMsg(l.ctrl, typ, data); err != nil {
		_ = l.ctrl.Close() // a partial frame makes the stream unusable
		return err
	}
	return nil
}

func (l *liveLink) readControl() error {
	for {
		typ, err := proto.ReadType(l.ctrl)
		if err != nil {
			return fmt.Errorf("控制连接已断开：%w", err)
		}
		if l.watchOnly && !proto.WatchHostControl(typ) {
			return fmt.Errorf("仅观看会话收到意外控制消息：%d", typ)
		}
		switch typ {
		case proto.CtrlAppWindowList, proto.CtrlAppWindowFrame:
			err = l.readAppReply(typ)
		case proto.CtrlPong:
			l.pong(time.Now())
		case proto.CtrlPeerInfo:
			var b []byte
			b, err = proto.ReadBlob(l.ctrl, 8192)
			if err == nil {
				l.applyPeerInfo(b)
			}
		case proto.CtrlBitrate:
			b, readErr := proto.ReadN(l.ctrl, 4)
			err = readErr
			if err == nil {
				l.noteBitrate(b)
			}
		case proto.CtrlQualityResult:
			b, readErr := proto.ReadN(l.ctrl, proto.QualityMessageSize)
			err = readErr
			if err == nil {
				err = l.applyQualityResult(b)
			}
		case proto.CtrlQualityApplied:
			b, readErr := proto.ReadN(l.ctrl, proto.QualitySettingsSize)
			err = readErr
			if err == nil {
				err = l.applySettingsResult(b)
			}
		case proto.CtrlDisplayModeOK:
			_, err = proto.ReadN(l.ctrl, 16) // legacy display-mode reply
		case proto.CtrlDisplaySwitched:
			err = l.readDisplayResult()
		case proto.CtrlPrivacyOK:
			var b []byte
			b, err = proto.ReadN(l.ctrl, 8)
			if err == nil {
				on := binary.LittleEndian.Uint32(b[4:]) != 0
				l.presenter.update(func(m *liveSessionModel) { m.privacy = on })
			}
		case proto.CtrlSASResult:
			var b []byte
			b, err = proto.ReadN(l.ctrl, 4)
			if err == nil {
				l.sasNotice(binary.LittleEndian.Uint32(b) != 0)
			}
		case proto.CtrlPowerResult:
			var pb []byte
			pb, err = proto.ReadN(l.ctrl, 4)
			if err == nil {
				l.powerNotice(binary.LittleEndian.Uint32(pb) != 0)
			}
		case proto.CtrlClipText:
			b, readErr := proto.ReadBlob(l.ctrl, maxClipboardBytes)
			err = readErr
			if err == nil {
				l.remoteClipboard(string(b))
			}
		case proto.CtrlClipImage:
			_, err = proto.ReadBlob(l.ctrl, 8<<20)
		case proto.CtrlTerminalData, proto.CtrlTerminalClose, proto.CtrlPortMapData,
			proto.CtrlPortMapClose, proto.CtrlPortMapResult, proto.CtrlSvcData:
			var b []byte
			b, err = proto.ReadBlob(l.ctrl, toolChunkBytes)
			if err == nil {
				err = l.handleTool(typ, b)
			}
		default:
			return fmt.Errorf("会话收到未知控制消息：%d", typ)
		}
		if err != nil {
			return fmt.Errorf("读取会话状态：%w", err)
		}
	}
}

func (l *liveLink) applyPeerInfo(b []byte) {
	var pi ident.PeerInfo
	if json.Unmarshal(b, &pi) != nil {
		return
	}
	l.presenter.update(func(m *liveSessionModel) {
		if pi.VideoRatesV1 {
			m.ratesAt = time.Now()
			m.stats.CaptureFPS = fmt.Sprintf("%.1f", float64(pi.CaptureFPS10)/10)
			m.stats.EncodeFPS = fmt.Sprintf("%.1f fps", float64(pi.EncodeFPS10)/10)
		}
		m.displaySwitchV1 = m.displaySwitchV1 || pi.DisplaySwitchV1
		q := &m.quality
		controlling := q.authorized && !l.watchOnly && !l.videoOnly
		if l.desktop == nil {
			m.limitedAssist = m.limitedAssist || pi.LimitedAssist
			l.blockClipboard.Store(m.limitedAssist)
		}
		m.smartMouse = controlling && pi.SmartMouseV1
		m.relativeDisplay, m.relativeUntil = 0, time.Time{}
		if m.smartMouse && pi.RelativeDisplay > 0 && int64(pi.RelativeDisplay) <= int64(len(m.displays)) {
			m.relativeDisplay = int(pi.RelativeDisplay)
			m.relativeUntil = time.Now().Add(3 * time.Second)
		}
		m.appWindowsV1 = controlling && l.desktop == nil && l.presenter.apps != nil && pi.AppWindowsV1
		q.supported = controlling && (q.supported || pi.QualityControlV1)
		q.settings = controlling && (q.settings || pi.QualitySettingsV1)
		// Only the admitted public desktop peer receives a broker policy.
		// This is not the selected route: never derive a cap from bitrate stats.
		q.relayPolicy = 0
		if controlling && l.desktop != nil && proto.ValidQualityKbps(pi.RelayMaxKbps) {
			q.relayPolicy = int32(pi.RelayMaxKbps)
		}
		if proto.ValidQualityKbps(pi.ActiveVideoKbps) {
			q.applied = int32(pi.ActiveVideoKbps)
		}
		if pi.ActiveVideoFPS != 0 && proto.ValidQualityFPS(pi.ActiveVideoFPS) {
			q.appliedFPS = int32(pi.ActiveVideoFPS)
		}
		q.peerHz = pi.DisplayRefreshHz // selected physical mode or zero, never infer it from FPS
		// A peer that never declared a ceiling keeps the legacy 144 FPS limit.
		if pi.MaxQualityFPS != 0 && proto.ValidQualityFPS(pi.MaxQualityFPS) {
			q.peerMaxFPS = int32(pi.MaxQualityFPS)
		}
		// Public-route identity comes from the authenticated invitation.
		if l.desktop == nil {
			if name := livePeerText(pi.DeviceName, 96); name != "" {
				m.peerName = name
			}
			if id := livePeerText(pi.DeviceID, 128); id != "" {
				m.conn.DeviceID = id
			}
		}
		if version := livePeerText(pi.Version, 48); version != "" {
			m.conn.Version = version
		}
		if osName := livePeerText(pi.OS, 128); osName != "" {
			m.conn.OS = osName
		}
		if enc := livePeerText(pi.Encoder, 80); enc != "" {
			m.conn.Codec = enc
		}
		l.presenter.tryInitialQualityLocked()
	})
}

const liveRTTFreshness = 3 * time.Second

// sasNotice reports the peer's answer to Ctrl+Alt+Del. The host can only inject
// it while running with system privileges, so a refusal is a fact to show, not
// a silent no-op.
func (l *liveLink) sasNotice(ok bool) {
	l.presenter.update(func(m *liveSessionModel) {
		if ok {
			m.status = "已发送 Ctrl+Alt+Del：被控端已执行"
			return
		}
		m.status = "Ctrl+Alt+Del 未执行：被控端缺少系统权限"
	})
}

// powerNotice reports only what the host accepted. Nothing stronger can ever
// arrive: once the command runs the machine goes down and stops answering.
func (l *liveLink) powerNotice(ok bool) {
	action, known := power.Parse(l.presenter.pendingPower.Swap(0))
	label := action.Label()
	if !known {
		label = "电源"
	}
	l.presenter.update(func(m *liveSessionModel) {
		if ok {
			m.status = fmt.Sprintf("已请求被控端%s：%s后执行（本机可用 shutdown /a 取消）", label, power.DelayText())
			return
		}
		m.status = label + "请求被拒绝：需要已认证的控制会话，且不是观看模式"
	})
}

func (l *liveLink) pong(now time.Time) {
	l.pingMu.Lock()
	defer l.pingMu.Unlock()
	if l.pendingPing.IsZero() {
		return
	}
	if elapsed := now.Sub(l.pendingPing); elapsed >= 0 && elapsed <= liveRTTFreshness {
		l.rtt, l.lastPong = elapsed, now
	}
	l.pendingPing = time.Time{}
}

func (l *liveLink) measureRTT(now time.Time) (time.Duration, bool, error) {
	l.pingMu.Lock()
	if !l.pendingPing.IsZero() && now.Sub(l.pendingPing) > 15*time.Second {
		l.pingMu.Unlock()
		return 0, false, fmt.Errorf("对方长时间未响应，控制连接已中断")
	}
	send := l.pendingPing.IsZero()
	if send {
		l.pendingPing = now
	}
	rtt, fresh := l.rtt, !l.lastPong.IsZero() && now.Sub(l.lastPong) <= liveRTTFreshness
	l.pingMu.Unlock()
	if send {
		if err := l.send(proto.CtrlPing, nil); err != nil {
			return 0, false, fmt.Errorf("发送心跳：%w", err)
		}
	}
	return rtt, fresh, nil
}

func (l *liveLink) sample(ctx context.Context, units <-chan sessionAccessUnit) error {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	last := l.started
	var lastBytes, lastDecoded, lastCompleted, lastLost uint64
	var lastSubmitted, lastCoalesced, lastDrawn, lastPresented uint64
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
		now := time.Now()
		dt := now.Sub(last).Seconds()
		var rtt time.Duration
		var fresh bool
		if !l.videoOnly {
			var err error
			rtt, fresh, err = l.measureRTT(now)
			if err != nil {
				return err
			}
		}
		b, d, c, f := l.bytes.Load(), l.decoded.Load(), l.completed.Load(), l.lost.Load()
		fps := float64(d-lastDecoded) / dt
		kbps := float64(b-lastBytes) * 8 / (1000 * dt)
		completed, lost := c-lastCompleted, f-lastLost
		submitted, coalesced := l.presenter.frameCounts()
		drops, ns, drawn := l.queueDrops.Swap(0), l.decodeNS.Swap(0), l.presenter.drawn.Load()
		ms := float64(ns) / 1e6 / float64(max(1, d-lastDecoded))
		stats := desktopui.SessionStats{Duration: liveDuration(now.Sub(l.started))}
		if d > 0 { // Only measure output rates after the first validated decoded frame.
			stats.ReceiveFPS = fmt.Sprintf("%.1f fps", float64(completed)/dt)
			if count := l.presenter.presented.Load(); count > 0 {
				stats.PresentFPS = fmt.Sprintf("%.1f fps", float64(count-lastPresented)/dt)
				lastPresented = count
			}
			stats.DrawFPS = fmt.Sprintf("%.1f fps", float64(drawn-lastDrawn)/dt)
			stats.QueueDrops = fmt.Sprintf("%d 帧", drops)
			if d > lastDecoded {
				stats.DecodeMS = fmt.Sprintf("%.2f ms", ms)
			}
			stats.FPS = fmt.Sprintf("%.1f fps", fps)
			stats.SubmitFPS = fmt.Sprintf("%.1f fps", float64(submitted-lastSubmitted)/dt)
			stats.CoalescedFPS = fmt.Sprintf("%.1f 帧/秒", float64(coalesced-lastCoalesced)/dt)
		}
		if b > 0 {
			stats.Bitrate = streamhud.Bitrate(kbps)
		}
		if fps > 0 {
			stats.FrameInterval = fmt.Sprintf("%.1f ms", 1000/fps)
		}
		var lossPerMille uint32
		if total := completed + lost; total != 0 {
			loss := float64(lost) / float64(total)
			lossPerMille = uint32(loss * 1000)
			stats.Loss = fmt.Sprintf("%.1f%%", loss*100)
		}
		var route nat.ProbeResult
		if l.desktop != nil {
			route = desktopRouteSnapshot(l.desktop)
		}
		if fresh {
			stats.RTT = fmt.Sprintf("%d ms", rtt.Milliseconds())
		}
		l.presenter.update(func(m *liveSessionModel) {
			if now.Sub(m.ratesAt) < 3*time.Second {
				stats.CaptureFPS, stats.EncodeFPS = m.stats.CaptureFPS, m.stats.EncodeFPS
			}
			stats.Resolution = m.stats.Resolution
			m.stats = stats
			routeChanged := false
			if l.desktop != nil {
				previous := classifyInitialQualityRoute(m.conn)
				setAccountDesktopRoute(&m.conn, route)
				routeChanged = previous != classifyInitialQualityRoute(m.conn)
			}
			m.quality.expire(now)
			l.presenter.adaptLocked(now, qualitySample{fps: fps, kbps: kbps, ms: ms, loss: lossPerMille, rtt: rtt, fresh: fresh, drops: drops})
			if routeChanged || m.quality.deferredManual != nil {
				l.presenter.tryInitialQualityLocked()
			}
			if !m.displayBusy && !m.displayNoticeUntil.IsZero() && !now.Before(m.displayNoticeUntil) {
				m.displaySettled("")
			}
		})
		l.presenter.probeQualityWindow() // one admitted, mode-specific read, outside the UI lock
		last, lastBytes, lastDecoded, lastCompleted, lastLost = now, b, d, c, f
		lastSubmitted, lastCoalesced, lastDrawn = submitted, coalesced, drawn
		if l.videoOnly || l.watchOnly || l.desktop != nil {
			// Keep statistics local on read-only and typed ICE routes.
			continue
		}
		st := proto.StatsReport{
			LossMilliPercent: lossPerMille,
			DecodeQueue:      uint32(len(units)),
			RecvKbps:         uint32(kbps),
			FPSx10:           uint32(fps*10 + .5),
		}
		if fresh {
			st.RTTMs = uint32(rtt.Milliseconds())
		}
		if err := l.send(proto.CtrlStats, st.Marshal()); err != nil {
			return fmt.Errorf("发送会话统计：%w", err)
		}
	}
}

func liveDuration(d time.Duration) string {
	return streamhud.Duration(d)
}

func directSessionConnection(addr net.Addr) desktopui.SessionConnection {
	conn := desktopui.SessionConnection{Encryption: "无", Transport: "UDP 直连"}
	peer, ok := addr.(*net.TCPAddr)
	if !ok || peer == nil {
		return conn
	}
	if peer.IP.IsLoopback() || peer.IP.IsPrivate() || peer.IP.IsLinkLocalUnicast() {
		conn.Transport = "LAN P2P"
	}
	switch {
	case peer.IP.To4() != nil:
		conn.IPVersion = "IPv4"
	case peer.IP.To16() != nil:
		conn.IPVersion = "IPv6"
	}
	return conn
}

func livePeerText(s string, maxRunes int) string {
	var b strings.Builder
	count := 0
	for _, r := range strings.TrimSpace(s) {
		if count >= maxRunes {
			break
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.IsSpace(r) {
			r = ' '
		}
		b.WriteRune(r)
		count++
	}
	return strings.TrimSpace(b.String())
}
