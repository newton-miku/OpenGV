package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"opengv/internal/desktopcore"
	"opengv/internal/desktopui"
	"opengv/internal/frameclock"
	"opengv/internal/ident"
	"opengv/internal/mediapref"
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
func runLiveSession(parent context.Context, addr, password string, watchOnly bool, p *livePresenter, input *liveInputQueue, codecMask byte) error {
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
	conn := directSessionConnection(ctrl.RemoteAddr())
	self.VideoRepairV1 = !watchOnly && classifyInitialQualityRoute(conn) == qualityLAN
	if !watchOnly {
		self.DesktopCodecsV1 = codecMask
		self.ClipboardTextOnly = true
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
	if self.VideoRepairV1 && neg.mediaBinding != (proto.MediaBinding{}) {
		link.repair = newLANRepair()
	}
	// A new LAN receiver advertises its permission scope just after codec
	// negotiation. Never forward a local copy before that first peer report.
	link.blockClipboard.Store(true)
	return link.play(ctx, neg, conn,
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
	l.frameClock = frameclock.New()
	if l.traceLoopback() {
		l.presenter.pipeline = &loopbackPipeline{clock: l.frameClock}
	}
	l.started, l.displayCount, l.initialDisplay = time.Now(), len(neg.displays), neg.displayIndex
	l.clipCtx = ctx
	if !l.watchOnly && !l.videoOnly && clipboardRead != nil {
		l.clipPastes = make(chan clipboardPaste)
	}
	l.displayResults = make(chan proto.DisplaySwitchResult, 2)
	if l.watchOnly {
		l.input = nil
	}
	l.presenter.update(func(m *liveSessionModel) {
		if name := livePeerText(neg.peerName, 96); name != "" {
			m.peerName = name
		}
		m.displays = liveDisplayNames(neg.displays)
		m.stream.sources = neg.displays
		m.displayIndex, m.displayName = neg.displayIndex, m.displays[neg.displayIndex]
		m.quality.authorized = !l.watchOnly && !l.videoOnly // play is entered only after admission
		if l.desktop != nil {
			l.allowClipboard(m, m.quality.authorized)
		}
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
	if l.desktop == nil && !l.videoOnly && !l.watchOnly && classifyInitialQualityRoute(conn) == qualityLAN {
		l.gapTimer = time.NewTimer(time.Hour)
		l.gapTimer.Stop()
		defer l.gapTimer.Stop() // after workers have joined
	}
	// Delay registration only for fast local sessions. The host can fill
	// the three-frame queue in ~21ms at 144Hz while the MFT is opening.
	// Never gate account presence, WAN negotiation, or a low-rate session.
	if register != nil && l.gapTimer != nil && neg.server.FPS >= 90 {
		l.decoderReady = make(chan struct{})
	}
	// One preference snapshot for registration, startup, and all display
	// changes. A forced software decoder never waits for D3D11 startup.
	preferD3D11 := mediapref.PreferHardwareDecode()
	if l.desktop != nil && !preferD3D11 {
		l.codecMask = 0 // no forced-software public offer, even after a preference change
		l.publicProbe = nil
	}
	units := make(chan sessionAccessUnit, l.prepareVideoQueue(neg.server, preferD3D11))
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
		if l.publicProbe != nil && !l.watchOnly && !l.videoOnly {
			l.publicOffer = make(chan struct{}, 1)
			start(func() error { return l.answerPublicOffer(ctx) })
		}
	}
	// Publishing the tool sender can immediately open a requested tool.
	// Its first write needs the same initialized context as the other senders.
	if !l.videoOnly {
		l.presenter.setControl(l.send)
		l.presenter.setToolControl(l.sendTool)
	}
	if l.desktop != nil {
		start(func() error { return l.readDesktopControl(ctx) })
	} else {
		start(l.readControl)
		if l.gapTimer != nil && l.repair != nil {
			start(func() error { return l.sendRepairs(ctx) })
		}
	}
	if !l.watchOnly && !l.videoOnly && l.presenter.apps != nil {
		start(func() error { return l.runAppWindows(ctx) })
	}
	if !l.watchOnly && !l.videoOnly && l.presenter.qualityRequests != nil {
		start(func() error { return l.sendQualityRequests(ctx) })
	}
	if l.input != nil {
		start(func() error { return l.input.run(ctx, l) })
	}
	start(func() error { return l.syncClipboard(ctx) })
	start(func() error { return l.sample(ctx, units) })
	start(func() error { return l.readVideo(ctx, video, units) })
	start(func() error { return l.decodeVideo(ctx, neg.server, units, first, preferD3D11) })
	if register != nil {
		start(func() error {
			if err := l.waitDecoderReady(ctx); err != nil {
				return err
			}
			return register(ctx, first)
		})
	}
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
			// First-use log formatting and I/O can span multiple frame
			// periods. Never serialize them with the next decoder Feed.
			log.Printf("OpenGV first decoded frame: %d × %d", l.firstWidth, l.firstHeight)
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

func (l *liveLink) waitDecoderReady(ctx context.Context) error {
	if l.decoderReady != nil {
		limit := 120 * time.Millisecond
		if l.uhdColdBase > 0 {
			// Creating the first D3D11 device can itself take >250 ms.
			// There is no video to buffer until we register. A ready
			// decoder never waits here and cancellation remains immediate.
			limit = 350 * time.Millisecond
		}
		select {
		case <-l.decoderReady:
		case <-ctx.Done():
		case <-time.After(limit): // registration cannot depend on the first packet
		}
	}
	return ctx.Err()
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
	frameClock                   frameclock.Clock
	holdStart                    time.Time // video producer only, QPC for sub-ms repair measurements
	receiver                     desktopcore.Receiver
	decoderReady                 chan struct{}
	uhdColdBase                  int // immutable after startup; 0 outside UHD decoder candidates
	uhdFirstKey                  atomic.Bool
	uhdBootLast                  atomic.Int64              // early D3D11 delivery, elapsed Go time
	firstWidth, firstHeight      int                       // published once by close(first); independent of subsequent resizes
	lastReadbackMerge            atomic.Pointer[time.Time] // at most four successful cold-start substitutions
	readbackUntil                atomic.Int64              // elapsed ns since started; only while steady readback is making progress
	readbackSpare                atomic.Int64              // one short spike after proven, uncongested catch-up
	sharedUntil                  atomic.Int64              // elapsed ns, separate from forced CPU readback
	sharedFlight                 atomic.Int64              // grant held by one in-flight AU on a proven, idle worker
	sharedProgress               atomic.Int64              // last confirmed delivery within a bounded burst
	pressureReadback             atomic.Bool               // session-local, independent of a failed texture import
	gapTimer                     *time.Timer               // producer arms it, decoder receives; LAN control only
	repair                       *lanRepair                // nil outside bound LAN control sessions
	hostTail                     atomic.Pointer[liveHostTail]
	queueDrops                   atomic.Uint64
	decodeStats                  liveDecodeStats
	openModern                   func(int, int, int, bool, byte) (liveVideoDecoder, error)
	codecMask                    byte
	publicProbe                  *sessionDecoderProbe
	publicOffer                  chan struct{}
	publicVideo                  atomic.Uint32 // 0 pending; 1 + negotiated mask, including AVC-only
	ctrl                         net.Conn
	desktop                      nat.DesktopLink
	desktopCtx                   context.Context
	viewPath                     liveRouteSource // local observation only; never used to send
	presenter                    *livePresenter
	input                        *liveInputQueue
	watchOnly                    bool
	videoOnly                    bool // Account viewing has no application control channel, even for pings.
	started                      time.Time
	displayCount, initialDisplay int
	displayResults               chan proto.DisplaySwitchResult
	writeMu                      sync.Mutex
	blockClipboard               atomic.Bool
	clipCtx                      context.Context
	clipPastes                   chan clipboardPaste // unbuffered, input to poller only
	clipMu                       sync.Mutex
	clipCursor                   clipboardCursor
	clipText                     string
	// punch is the controller half of -desktop-punch; nil keeps ICE only.
	punch                  *desktopPunch
	pingMu                 sync.Mutex
	pendingPing, lastPong  time.Time
	pingStart              time.Time // frame clock, for elapsed RTT only
	rttUsed                bool      // one response is evidence once, even while the HUD still shows it
	discardPong            bool      // a heartbeat straddled a path change; still enforce its timeout
	rtt                    time.Duration
	bytes, completed, lost atomic.Uint64
}

func (l *liveLink) send(typ uint32, data []byte) error {
	return l.sendWhen(typ, data, nil)
}

func (l *liveLink) sendWhen(typ uint32, data []byte, current func() bool) error {
	if l.videoOnly {
		return fmt.Errorf("只读视频链路没有控制通道：%d", typ)
	}
	if l.watchOnly && !proto.WatchClientControl(typ) {
		return fmt.Errorf("仅观看会话不支持发送控制消息 %d", typ)
	}
	l.writeMu.Lock()
	defer l.writeMu.Unlock()
	if current != nil && !current() {
		return nil // revoked while waiting behind another control write
	}
	if typ == proto.CtrlPing {
		// Exclude time spent queued behind clipboard and other local writes.
		// Do not hold pingMu during I/O: replies can race the write return.
		l.pingMu.Lock()
		l.pendingPing = time.Now()
		l.pingStart = l.frameClock.Stamp(l.pendingPing)
		l.pingMu.Unlock()
	}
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
			epoch := l.clipboardEpoch()
			if !l.clipboardCurrent(epoch) {
				err = proto.DiscardBlob(l.ctrl, maxClipboardBytes)
			} else {
				var b []byte
				b, err = proto.ReadBlob(l.ctrl, maxClipboardBytes)
				if err == nil {
					l.applyRemoteClipboard(epoch, string(b))
				}
			}
		case proto.CtrlClipImage:
			err = proto.DiscardBlob(l.ctrl, 8<<20) // legacy host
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

// The peer report is advisory. Keep old versions, outliers and expired
// readings out of the diagnostic panel and out of adaptation decisions.
func (m *liveSessionModel) updateHostReadings(pi ident.PeerInfo, now time.Time) {
	m.ratesAt = time.Time{}
	m.stats.CaptureFPS, m.stats.EncodeFPS = "", ""
	m.stats.VideoWriteP95, m.stats.CaptureWriteP95 = "", ""
	if !pi.VideoRatesV1 || pi.CaptureFPS10 > 10000 || pi.EncodeFPS10 > 10000 {
		return
	}
	m.ratesAt = now
	m.stats.CaptureFPS = fmt.Sprintf("%.1f", float64(pi.CaptureFPS10)/10)
	m.stats.EncodeFPS = fmt.Sprintf("%.1f fps", float64(pi.EncodeFPS10)/10)
	if now.Before(m.hostTimingAfter) {
		return // the host's rolling window can still include the previous path
	}
	if us := pi.VideoWriteP95US; us != 0 && us <= 10_000_000 {
		m.stats.VideoWriteP95 = liveLatency(time.Duration(us) * time.Microsecond)
		if total := pi.CaptureWriteP95US; total != 0 && total <= 10_000_000 {
			m.stats.CaptureWriteP95 = liveLatency(time.Duration(total) * time.Microsecond)
		}
	}
}

func (m *liveSessionModel) copyHostReadings(stats *desktopui.SessionStats, now time.Time) {
	if !m.ratesAt.IsZero() && now.Sub(m.ratesAt) < 3*time.Second {
		stats.CaptureFPS, stats.EncodeFPS = m.stats.CaptureFPS, m.stats.EncodeFPS
		stats.VideoWriteP95, stats.CaptureWriteP95 = m.stats.VideoWriteP95, m.stats.CaptureWriteP95
	}
}

func (l *liveLink) applyPeerInfo(b []byte) (offerPublicVideo bool) {
	// Legacy {} is valid, but invalid UTF-8, null and a malformed
	// restriction must not admit clipboard polling on the first report.
	var report *struct {
		ident.PeerInfo
		Scope proto.AssistRestriction `json:"limitedAssist"`
	}
	err := json.Unmarshal(b, &report)
	if report == nil {
		return false
	}
	if err != nil || report.Scope.Invalid || !utf8.Valid(b) {
		if l.desktop == nil && report.Scope.Denied {
			l.presenter.update(func(m *liveSessionModel) {
				m.limitedAssist = true
				l.allowClipboard(m, false)
			})
		}
		return false
	}
	pi := report.PeerInfo
	pi.LimitedAssist = report.Scope.Denied
	l.presenter.update(func(m *liveSessionModel) {
		now := time.Now()
		m.updateHostReadings(pi, now)
		if l.repair != nil {
			enabled := pi.VideoRepairV1 && pi.LimitedAssist && l.gapTimer != nil &&
				m.quality.authorized && !m.ended && !l.videoOnly && !l.watchOnly && l.desktop == nil
			if l.repair.enabled.Swap(enabled) && !enabled {
				l.repair.epoch.Add(1)
			}
		}
		controlling := m.quality.authorized && !l.watchOnly && !l.videoOnly
		offerPublicVideo = l.desktop != nil && pi.PublicVideoV1 && controlling && !m.ended
		if controlling && !m.ended && (l.desktop == nil && l.gapTimer != nil || l.desktop != nil && l.publicVideo.Load() != 0) {
			// This optional write watermark is advisory. Only the decoder
			// may turn it into a budgeted request, never the control reader.
			if n := pi.VideoTailV1; n > 0 && n <= 1<<16 {
				l.hostTail.Store(&liveHostTail{id: uint16(n - 1), at: now})
			} else {
				l.hostTail.Store(nil)
			}
		}
		m.displaySwitchV1 = m.displaySwitchV1 || pi.DisplaySwitchV1
		q := &m.quality
		if l.desktop == nil {
			m.limitedAssist = m.limitedAssist || pi.LimitedAssist
			l.allowClipboard(m, controlling && !m.limitedAssist && !m.ended)
		}
		m.terminalMode = negotiateTerminal(controlling && !m.limitedAssist && !m.ended, l.desktop != nil, pi.TerminalMuxV1)
		m.stream.enabled = controlling && !m.stream.timedOut && m.displaySwitchV1 && (m.stream.enabled || pi.StreamSizeV1)
		m.smartMouse = controlling && pi.SmartMouseV1
		m.relativeDisplay, m.relativeUntil = 0, time.Time{}
		if m.smartMouse && pi.RelativeDisplay > 0 && int64(pi.RelativeDisplay) <= int64(len(m.displays)) {
			m.relativeDisplay = int(pi.RelativeDisplay)
			m.relativeUntil = time.Now().Add(3 * time.Second)
		}
		m.appWindowsV1 = controlling && !m.ended && l.presenter.apps != nil &&
			((l.desktop == nil && pi.AppWindowsV1) || (l.desktop != nil && pi.AppWindowPartsV1))
		q.supported = controlling && (q.supported || pi.QualityControlV1)
		q.settings = controlling && (q.settings || pi.QualitySettingsV1)
		// Only the admitted public desktop peer receives a broker policy.
		// This is not the selected route: never derive a cap from bitrate stats.
		q.relayPolicy = 0
		if controlling && l.desktop != nil && proto.ValidQualityKbps(pi.RelayMaxKbps) {
			q.relayPolicy = int32(pi.RelayMaxKbps)
		}
		m.observeSource(pi)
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
		l.presenter.tryInitialQualityLocked()
	})
	return offerPublicVideo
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
	end := l.frameClock.Stamp(now)
	l.pingMu.Lock()
	defer l.pingMu.Unlock()
	if l.pendingPing.IsZero() {
		return
	}
	// Keep the heartbeat and freshness checks on Go time. Only the
	// measured duration comes from the two frame-clock readings.
	age := now.Sub(l.pendingPing)
	elapsed := age
	if !l.pingStart.IsZero() && !end.IsZero() {
		elapsed = end.Sub(l.pingStart)
	}
	if !l.discardPong && age >= 0 && age <= liveRTTFreshness && elapsed >= 0 && elapsed <= liveRTTFreshness {
		l.rtt, l.lastPong, l.rttUsed = elapsed, now, false
	}
	l.pendingPing, l.pingStart, l.discardPong = time.Time{}, time.Time{}, false
}

// Pings carry no request ID. Keep the single outstanding ping (and its
// original disconnect deadline) until its pong arrives, but do not use the
// round trip to rate a different route. Called by the sampler under p.mu.
func (l *liveLink) refreshDesktopPath(m *liveSessionModel, route nat.ProbeResult, swapped bool, sample *qualitySample) bool {
	previous := m.conn
	setAccountDesktopRoute(&m.conn, route)
	changed := swapped || previous.Transport != m.conn.Transport || previous.ICEPair != m.conn.ICEPair || previous.IPVersion != m.conn.IPVersion
	if changed || m.conn.Transport == desktopui.SessionTransportUnavailable {
		l.pingMu.Lock()
		l.lastPong, l.rtt = time.Time{}, 0
		l.discardPong = !l.pendingPing.IsZero()
		l.pingMu.Unlock()
		m.stats.Network, m.stats.RTT, m.stats.Loss = desktopui.SignalUnknown, "", ""
		m.stats.RTTTrend = desktopui.RTTTrend{}
		m.stats.VideoWriteP95, m.stats.CaptureWriteP95 = "", ""
		m.hostTimingAfter = time.Now().Add(3 * time.Second)
		*sample = qualitySample{}
		m.stats.Bitrate, m.stats.VideoKbps = "", 0
		if changed {
			// Even a direct-to-direct switch can change the latency floor.
			m.quality.adaptive.changePath(classifyInitialQualityRoute(m.conn))
			// A reply may now reflect a different route's budget.
			m.quality.window.adjusting = false
		}
	}
	return changed
}

func (l *liveLink) measureRTT(now time.Time) (time.Duration, bool, bool, error) {
	l.pingMu.Lock()
	if !l.pendingPing.IsZero() && now.Sub(l.pendingPing) > 15*time.Second {
		l.pingMu.Unlock()
		return 0, false, false, fmt.Errorf("对方长时间未响应，控制连接已中断")
	}
	send := l.pendingPing.IsZero()
	l.pingMu.Unlock()
	if send {
		if err := l.send(proto.CtrlPing, nil); err != nil {
			return 0, false, false, fmt.Errorf("发送心跳：%w", err)
		}
		now = time.Now()
	}
	l.pingMu.Lock()
	defer l.pingMu.Unlock()
	valid := !l.lastPong.IsZero() && now.Sub(l.lastPong) <= liveRTTFreshness
	fresh := valid && !l.rttUsed
	l.rttUsed = true
	return l.rtt, valid, fresh, nil
}

// Shift the previous snapshot, leaving missed seconds empty. Only a new
// pong fills the latest slot; the text readout can stay valid for longer.
func nextLiveRTTTrend(trend desktopui.RTTTrend, slots int, rtt time.Duration, fresh bool) desktopui.RTTTrend {
	if slots > 0 {
		slots = min(slots, len(trend.Samples))
		kept := copy(trend.Samples[:], trend.Samples[slots:])
		clear(trend.Samples[kept:])
		trend.Valid >>= slots
	}
	if fresh {
		const latest = len(trend.Samples) - 1
		trend.Samples[latest] = uint16(rtt.Milliseconds()) // pong bounds RTT to 0..3s
		trend.Valid |= 1 << latest
	}
	return trend
}

// Accumulate sparse windows for at most three seconds. A single lost cursor
// update must not look like sustained congestion and trigger a bitrate cut.
type liveFrameLoss struct {
	started         time.Time
	frames, missing uint64
}

func (w *liveFrameLoss) observe(now time.Time, completed, missing uint64) (uint32, uint64) {
	if w.started.IsZero() || now.Sub(w.started) >= 3*time.Second {
		*w = liveFrameLoss{started: now}
	}
	w.frames += completed + missing
	w.missing += missing
	if w.frames < 20 {
		return 0, 0
	}
	loss, n := uint32(1000*w.missing/w.frames), w.frames
	*w = liveFrameLoss{}
	return loss, n
}

// Commit a decoder submission and all of its validated outputs together.
// The sampler must never take a feed duration from one interval and count
// its frames in the next. No decoder or UI work runs under this lock.
type liveDecodeStats struct {
	mu          sync.Mutex
	total       uint64
	merged      uint64 // confirmed GPU substitutions this interval, not CPU outputs
	steady      uint64 // subset after the first-second warmup
	elapsed     time.Duration
	queued      liveTimeWindow
	longestHold time.Duration
}

type readbackMerge uint8

const (
	noMerge readbackMerge = iota
	coldMerge
	pressureMerge
)

// Only submitted AUs enter the queue statistics. Neither interval
// includes the actual Feed call or the subsequent output drain.
func (s *liveDecodeStats) recordFeed(outputs uint64, feed time.Duration, u sessionAccessUnit, start time.Time, merge readbackMerge) {
	s.mu.Lock()
	if merge != noMerge {
		s.merged++
		if merge == pressureMerge {
			s.steady++
		}
	}
	if !u.queuedAt.IsZero() && !start.Before(u.queuedAt) {
		s.queued.push(start.Sub(u.queuedAt))
		s.longestHold = max(s.longestHold, u.held)
	}
	s.total += outputs
	s.elapsed += feed
	s.mu.Unlock()
}

type liveDecoderDelays struct {
	count                       int
	merged, steady              uint64
	queueP95, queueMax, holdMax time.Duration
}

// Paired reads can hide overload from mean Feed time and prevent drops.
// Count sustained reliance on them as local pressure, never packet loss.
// Exclude startup and tiny samples; adaptation still needs three windows.
func (d liveDecoderDelays) readbackBusy(work uint64) bool {
	return work >= 30 && d.steady >= (work+7)/8
}

func (s *liveDecodeStats) sample() (uint64, time.Duration, liveDecoderDelays) {
	var waits [len(s.queued.values)]time.Duration
	s.mu.Lock()
	queued := s.queued.take(waits[:])
	total, elapsed, held, merged, steady := s.total, s.elapsed, s.longestHold, s.merged, s.steady
	s.elapsed, s.longestHold, s.merged, s.steady = 0, 0, 0, 0
	s.mu.Unlock()
	p95, longest := liveTimePercentile(queued)
	return total, elapsed, liveDecoderDelays{len(queued), merged, steady, p95, longest, held}
}

// Ignore a partial first window, catch-up ticks, long waits and windows
// with no new DXGI image (minimized, occluded, or no callback support).
func measuredPresentationFPS(previous, count uint64, seconds float64) float64 {
	if previous == 0 || count <= previous || seconds < .75 || seconds > 1.5 {
		return 0
	}
	return float64(count-previous) / seconds
}

const loopbackPrefix = "OpenGV loopback: "

// All frame counters are cumulative except the queue and merge counters.
type loopbackReading struct {
	Pipeline                                                  *pipelineReading `json:",omitempty"`
	QueueP95US, QueueMaxUS, HoldMaxUS                         int64
	ElapsedMS                                                 int64
	Received, Decoded, Submitted, Coalesced, Drawn, Presented uint64
	QueueDrops, ReadbackMerged, ReadbackSteady                uint64
	P95US, MaxUS                                              int64
}

func (l *liveLink) traceLoopback() bool {
	if l.ctrl == nil || l.desktop != nil || l.watchOnly || l.videoOnly || os.Getenv("OGV_LOOPBACK_METRICS") != "1" {
		return false
	}
	peer, ok := l.ctrl.RemoteAddr().(*net.TCPAddr)
	return ok && peer != nil && peer.IP.IsLoopback()
}

func (l *liveLink) sample(ctx context.Context, units <-chan sessionAccessUnit) error {
	trendAt := time.Now()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	last := l.started
	// A diagnostic parent can sample its own synthetic stream even if
	// Windows deactivates the connection popover. Never send this record
	// over the wire or include any account/peer/input fields.
	trace := l.presenter.pipeline
	if read := l.presenter.readWindowHz; trace != nil && read != nil {
		go trace.measureWindow(read)
	}
	var path liveRouteSource = l.desktop
	if l.videoOnly {
		path = l.viewPath
	}
	// A replacement can have the same public labels as the previous ICE
	// pair. Observe the local generation, not addresses or peer claims.
	switcher, _ := path.(interface{ Swaps() uint64 })
	var swaps uint64
	var losses liveFrameLoss
	var lastBytes, lastDecoded, lastCompleted, lastLost uint64
	var lastSubmitted, lastCoalesced, lastDrawn, lastPresented uint64
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
		var rtt time.Duration
		var valid, fresh bool
		if !l.videoOnly {
			var err error
			rtt, valid, fresh, err = l.measureRTT(time.Now())
			if err != nil {
				return err
			}
		}
		// The heartbeat may block on the control writer. Take both the
		// timestamp and counters afterwards, not on opposite sides of it.
		now := time.Now()
		dt := now.Sub(last).Seconds()
		if dt <= 0 {
			continue
		}
		// Keep the trend on the ticker's grid, independent of session startup
		// time. A late heartbeat and its catch-up tick can share one slot.
		advance := now.Sub(trendAt).Round(time.Second)
		trendAt = trendAt.Add(advance)
		swapped := false
		if switcher != nil {
			n := switcher.Swaps()
			swapped, swaps = n != swaps, n
		}
		b, c, f := l.bytes.Load(), l.completed.Load(), l.lost.Load()
		d, decodeTime, delays := l.decodeStats.sample()
		fps := float64(d-lastDecoded) / dt
		kbps := float64(b-lastBytes) * 8 / (1000 * dt)
		completed, lost := c-lastCompleted, f-lastLost
		submitted, coalesced := l.presenter.frameCounts()
		drops, drawn := l.queueDrops.Swap(0), l.presenter.drawn.Load()
		// A confirmed replacement decoded both AUs. Charge both to local
		// decoder load but never count a private copy as output or presentation.
		work := d - lastDecoded + delays.merged
		ms := float64(decodeTime) / float64(time.Millisecond) / float64(max(1, work))
		var p95, longest time.Duration
		var presentFPS float64
		stats := desktopui.SessionStats{Duration: liveDuration(now.Sub(l.started)), VideoBytes: b}
		if d > 0 { // Only measure output rates after the first validated decoded frame.
			stats.ReceiveFPS = fmt.Sprintf("%.1f fps", float64(completed)/dt)
			if count := l.presenter.presented.Load(); count > 0 {
				presentFPS = measuredPresentationFPS(lastPresented, count, dt)
				stats.PresentFPS = fmt.Sprintf("%.1f fps", float64(count-lastPresented)/dt)
				lastPresented = count
				if p95, longest = l.presenter.presentGaps.sampleIntervals(trace != nil); p95 > 0 {
					stats.PresentGapP95 = fmt.Sprintf("%.2f ms", float64(p95)/float64(time.Millisecond))
					stats.PresentGapMax = fmt.Sprintf("%.2f ms", float64(longest)/float64(time.Millisecond))
				}
			}
			stats.DrawFPS = fmt.Sprintf("%.1f fps", float64(drawn-lastDrawn)/dt)
			stats.QueueDrops = fmt.Sprintf("%d 帧", drops)
			if delays.count >= 20 {
				stats.DecodeQueueP95 = liveLatency(delays.queueP95)
			}
			if d > lastDecoded {
				stats.DecodeMS = fmt.Sprintf("%.2f ms", ms)
			}
			stats.FPS = fmt.Sprintf("%.1f fps", fps)
			stats.SubmitFPS = fmt.Sprintf("%.1f fps", float64(submitted-lastSubmitted)/dt)
			stats.CoalescedFPS = fmt.Sprintf("%.1f 帧/秒", float64(coalesced-lastCoalesced)/dt)
		}
		pressure := l.receiver.TakePressureDrops()
		if trace != nil {
			pipeline := trace.sample(pressure)
			pipeline.PressureReadback = l.pressureReadback.Load()
			r := loopbackReading{
				Pipeline:  &pipeline,
				ElapsedMS: now.Sub(l.started).Milliseconds(), Received: c, Decoded: d, Submitted: submitted, Coalesced: coalesced, Drawn: drawn, Presented: lastPresented,
				QueueP95US: delays.queueP95.Microseconds(), QueueMaxUS: delays.queueMax.Microseconds(), HoldMaxUS: delays.holdMax.Microseconds(),
				QueueDrops: drops, ReadbackMerged: delays.merged, ReadbackSteady: delays.steady, P95US: p95.Microseconds(), MaxUS: longest.Microseconds(),
			}
			data, _ := json.Marshal(r)
			_, _ = fmt.Fprintf(os.Stderr, "%s%s\n", loopbackPrefix, data)
		}
		if b > 0 {
			stats.Bitrate = streamhud.Bitrate(kbps)
			stats.VideoKbps = kbps
		}
		if fps > 0 {
			stats.FrameInterval = fmt.Sprintf("%.1f ms", 1000/fps)
		}
		lossPerMille, lossFrames := losses.observe(now, completed, lost)
		if total := completed + lost; total != 0 {
			loss := float64(lost) / float64(total)
			stats.Loss = fmt.Sprintf("%.1f%%", loss*100)
		}
		var route nat.ProbeResult
		if path != nil {
			route = desktopRouteSnapshot(path)
			if switcher != nil && switcher.Swaps() != swaps {
				// The swap straddled the counter read. Discard this sample
				// and let the next tick establish the new baseline.
				route = nat.ProbeResult{}
			}
		}
		if valid {
			stats.RTT = fmt.Sprintf("%d ms", rtt.Milliseconds())
		}
		sample := qualitySample{
			fps: float64(work) / dt, presentFPS: presentFPS, kbps: kbps, ms: ms, loss: lossPerMille, lossPending: lossFrames == 0,
			rtt: rtt, fresh: valid, drops: pressure, readbackBusy: delays.readbackBusy(work),
		}
		stats.Network = sample.signal(lossFrames)
		sample.fresh = fresh
		if !l.watchOnly && !l.videoOnly {
			stats.InputWaitP95, stats.InputWriteP95 = liveInputReadings(l.input.latencyP95(now))
		}
		l.presenter.update(func(m *liveSessionModel) {
			m.copyHostReadings(&stats, now)
			stats.Resolution = m.stats.Resolution
			stats.RTTTrend = nextLiveRTTTrend(m.stats.RTTTrend, int(advance/time.Second), rtt, fresh)
			m.stats = stats
			routeChanged := false
			if path != nil {
				routeChanged = l.refreshDesktopPath(m, route, swapped, &sample)
				if routeChanged || m.conn.Transport == desktopui.SessionTransportUnavailable {
					losses = liveFrameLoss{}
				}
			}
			m.quality.expire(now)
			l.presenter.adaptLocked(now, sample)
			l.presenter.autoStreamSizeLocked(now, sample)
			if routeChanged || m.quality.deferredManual != nil {
				l.presenter.tryInitialQualityLocked()
			}
			if !m.displayBusy && !m.displayNoticeUntil.IsZero() && !now.Before(m.displayNoticeUntil) {
				m.displaySettled("")
			}
		})
		l.presenter.scheduleWindowProbe() // never wait for the OS on the heartbeat worker
		last, lastBytes, lastDecoded, lastCompleted, lastLost = now, b, d, c, f
		lastSubmitted, lastCoalesced, lastDrawn = submitted, coalesced, drawn
		if l.videoOnly || l.watchOnly || l.desktop != nil || lossFrames == 0 {
			// Keep statistics local on read-only and typed ICE routes.
			// The legacy stats packet cannot distinguish unknown from zero
			// loss. Wait for actual evidence rather than signalling recovery.
			continue
		}
		st := proto.StatsReport{
			LossMilliPercent: lossPerMille,
			DecodeQueue:      uint32(len(units)),
			RecvKbps:         uint32(kbps),
			FPSx10:           uint32(fps*10 + .5),
		}
		if fresh {
			st.RTTMs = uint32(max(1, rtt.Milliseconds())) // zero represents no new measurement
		}
		if err := l.send(proto.CtrlStats, st.Marshal()); err != nil {
			return fmt.Errorf("发送会话统计：%w", err)
		}
	}
}

// Use the same RTT and loss thresholds as automatic quality. A single
// incomplete cursor update on an otherwise idle desktop is not a trend.
func (s qualitySample) signal(frames uint64) desktopui.NetworkSignal {
	switch {
	case frames >= 20 && s.loss >= qualityLossHigh:
		return desktopui.SignalHighFrameLoss
	case s.fresh && s.rtt >= qualityRTTHigh:
		return desktopui.SignalHighDelay
	case frames >= 20 && s.loss >= qualityLossElevated:
		return desktopui.SignalFrameLoss
	case s.fresh && s.rtt >= qualityRTTElevated:
		return desktopui.SignalElevatedDelay
	case s.fresh && s.rtt >= 0:
		return desktopui.SignalLowDelay
	default:
		return desktopui.SignalUnknown
	}
}

func liveInputReadings(wait, write time.Duration, samples int) (string, string) {
	if samples < 20 {
		return "", ""
	}
	return liveLatency(wait), liveLatency(write)
}

func liveLatency(d time.Duration) string {
	if d < 10*time.Microsecond {
		return "<0.01 ms"
	}
	return fmt.Sprintf("%.2f ms", float64(d)/float64(time.Millisecond))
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
