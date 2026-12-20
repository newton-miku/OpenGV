// ogv-host —— OpenGV 被控端（Go 实现）。
// 视频：DXGI Desktop Duplication + Media Foundation H264（cgo）；音频：WASAPI loopback；
// 输入：SendInput / 合成指针触控；控制面：TCP 47000，媒体：UDP 47001/47002。
package host

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/netip"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"opengv/internal/codec"
	"opengv/internal/ident"
	"opengv/internal/logx"
	"opengv/internal/media"
	"opengv/internal/mediapref"
	"opengv/internal/power"
	"opengv/internal/proto"
	"opengv/internal/svc"
	"opengv/internal/view"
	"opengv/internal/winapi"
)

var log = logx.New("OpenGV-go-host.log", true)

// ErrNoActiveDisplay is about this Windows session, not evidence that a cable is unplugged.
var ErrNoActiveDisplay = errors.New("当前 Windows 会话未枚举到活动显示器；请接回或启用显示器，或在被控机本地启用已安装的虚拟显示器，再重试")

type Host struct {
	ctrlLn     *net.TCPListener
	vid        *net.UDPConn
	aud        *net.UDPConn
	displays   []media.Display
	password   string
	noAuth     bool
	bitrate    atomic.Int32
	maxBitrate atomic.Int32 // last accepted user ceiling, independent of relay and congestion
	fps        atomic.Int32
	mu         sync.Mutex
	displayIdx int
	enabled    atomic.Bool
	ui         atomic.Pointer[view.HostUI]

	confirmAll bool
	confirmMu  sync.Mutex
	confirmReq *ConsentRequest

	localAssistance bool
	webInvite       bool // immutable: bounded browser MFT stream, never the capture texture
	assistPrefixes  []netip.Prefix
	assistAddress   string
	activeAssist    atomic.Pointer[AssistanceSession]
	acquireAssist   func() (func(), error)
	assistDeviceID  func() string
	closing         atomic.Bool
	closeOnce       sync.Once
	done            chan struct{}
	workers         sync.WaitGroup
	connMu          sync.Mutex
	conns           map[*net.TCPConn]struct{}
}

// Password 返回当前访问密码（显示在主窗口「本机」页）。
func (h *Host) Password() string { return h.password }

// NoAuthMode reports password-free assistance, which still requires local consent.
func (h *Host) NoAuthMode() bool { return h.noAuth }

// SetUI binds the legacy UI for connection status updates.
func (h *Host) SetUI(ui *view.HostUI) { h.ui.Store(ui) }

func (h *Host) refreshDisplays() {
	d := media.Displays()
	h.mu.Lock()
	h.displays = d // an empty enumeration must not advertise a detached output
	h.mu.Unlock()
}

func (h *Host) displayByDevice(name string) (media.Display, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, d := range h.displays {
		if d.DeviceName == name {
			return d, true
		}
	}
	return media.Display{}, false
}

type session struct {
	h                      *Host
	c                      net.Conn
	desktop                *desktopMediaLink
	wmu                    sync.Mutex
	rateWrites             sync.WaitGroup // at most one periodic report, joined after transport close
	cap                    *media.Capture
	enc                    *media.Encoder
	dispIdx                int
	devName                string
	capW                   int // encoder/wire dimensions; scalers retain the raw DXGI dimensions
	capH                   int
	inviteFrames           *webInviteFrames
	streamTier             uint32 // zero: native, no explicit cap yet
	streamScale            *streamScaler
	lastStreamResize       time.Time
	inviteTier             proto.InviteVideoTier // fixed before opening the encoder
	displayRefreshHz       uint32                // immutable until the selected capture is reopened
	vidAddr                *net.UDPAddr
	audAddr                *net.UDPAddr
	frameID                uint16
	videoTailV1            uint32             // video worker only; last complete local write, not an ACK
	repair                 *videoRepairSender // private to an admitted, bound LAN controller
	seq                    uint16
	stop                   atomic.Bool
	modeCh                 chan [3]uint32
	dispCh                 chan proto.DisplaySwitchRequest
	displays               []media.Display // immutable selection list sent during negotiation
	displaySwitchV1        bool
	ackedSwitchID          uint32 // video worker only; zero before a V1 switch or after a legacy switch
	ackedDisplay           int    // actual session index at that boundary, including restores
	gameLayout             atomic.Bool
	smartMouse             bool
	mouseScene             desktopMouseScene // video worker only
	apps                   *appWindowHub
	watchOnly              bool // fixed by the first control message
	limitedAssist          bool
	lanDeviceID            string // display label snapshotted after admission
	requestIDR             keyframeRequests
	codecMask, activeCodec byte
	publicVideo            atomic.Uint32 // first admitted reply only: 0 = legacy; otherwise 1 + decoder mask
	codecKey               bool
	onlyAVC                atomic.Bool
	requestedRate          atomic.Int32
	videoInput             atomic.Bool  // pulse from the admitted input path
	pacing                 streamPacing // exclusively owned by the pipeline/video worker
	qualityRequest         atomic.Pointer[qualityCommand]
	lastRelayLimit         int32        // video worker; zero = proven direct or no server cap
	reportedProfile        videoProfile // video worker, after session handshake
	fallbackDirty          bool         // standby MFT failed a bitrate change
	needsIDR               bool         // video worker only

	inputMu        sync.Mutex
	inputDisplay   media.Display
	mouseTarget    proto.InputEvent // last admitted absolute move since the previous observation
	inputOwner     proto.WindowStream
	mouseRelative  bool
	inputStopped   bool
	inputLocalDone <-chan struct{}
	inputPeerDone  <-chan struct{}
	inputOps       *sessionInputOps // nil uses the native input functions
	inputRejected  uint64           // 本会话未完整写入的 SendInput 批次数（inputMu 保护）

	clipboard         *sessionClipboard // nil unless this session was admitted for clipboard sync
	clipboardTextOnly bool              // TCP peer does not consume clipboard images

	// 终端、端口映射与文件传输：控制器可同时开一个 shell、多个 TCP 转发通道，
	// 以及一条寄生在控制通道上的文件传输（svc）通道。
	toolMu      sync.Mutex
	term        *termSession
	mux         *terminalMux
	extraPrompt bool // protected by inputMu; disallow remote approval
	ports       map[uint32]*portSession
	svc         *svcBridge
	toolsClosed bool

	heldMu  sync.Mutex
	heldKey map[heldKeyID]heldKey
	heldBtn map[int]bool

	lastEncoder string
	idrSeen     bool
	nvenc       bool
	nvencTried  bool

	// 实际发送码率采样：升速前先看画面真的用掉了多少带宽，
	// 否则静止桌面（DXGI 3fps）会把目标一路顶到上限。
	encBytes                  atomic.Uint64
	bwMu                      sync.Mutex
	bwPrev                    uint64
	bwPrevAt                  time.Time
	bwKbpsNow                 int
	badSamples                int
	captureFPS10, encodeFPS10 uint32
	ratesReady                bool
	videoTiming               *videoTiming
}

type heldKey struct {
	vk, scan int
	ext      bool
}

type heldKeyID struct {
	code        int
	byScan, ext bool
}

func (k heldKey) id() heldKeyID {
	if k.scan != 0 {
		return heldKeyID{code: k.scan, byScan: true, ext: k.ext}
	}
	return heldKeyID{code: k.vk, ext: k.ext}
}

// A legacy VK-only release can omit the scan and flag. Resolve each held
// variant first so one rejected key-up cannot undo the other releases.
func (s *session) heldVariants(k heldKey) []heldKey {
	s.heldMu.Lock()
	defer s.heldMu.Unlock()
	var releases []heldKey
	for _, pressed := range s.heldKey {
		if pressed.vk == k.vk && (!k.ext || pressed.ext) {
			releases = append(releases, pressed)
		}
	}
	return releases
}

func (s *session) send(typ uint32, payload []byte) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	return s.sendLocked(typ, payload)
}

// Both transports share the same publication order, including periodic reports.
func (s *session) sendLocked(typ uint32, payload []byte) error {
	if s.desktop != nil {
		return s.desktop.peer.WriteControl(s.desktop.ctx, typ, payload)
	}
	if s.watchOnly && !proto.WatchHostControl(typ) {
		return fmt.Errorf("watch session: unexpected outgoing control %d", typ)
	}
	if err := s.c.SetWriteDeadline(time.Now().Add(2 * time.Second)); err != nil {
		return err
	}
	if err := proto.WriteMsg(s.c, typ, payload); err != nil {
		_ = s.c.Close() // a partial message leaves the stream unsynchronized
		return err
	}
	return nil
}

// transportOf 按对端地址判断链路形态（当前实现只有直连；relay/P2P 打洞预留枚举值）。
func transportOf(a net.Addr) string {
	host, _, err := net.SplitHostPort(a.String())
	if err != nil {
		return "LAN 直连"
	}
	ip := net.ParseIP(host)
	if ip == nil || ip.IsLoopback() || ip.IsPrivate() {
		return "LAN 直连"
	}
	return "UDP 直连"
}

// limitedAssist is set after control admission. The browser uses the same
// listener implementation, but is not a LAN desktop controller.
func (s *session) allowVideoTail() bool {
	return s.desktop == nil && s.limitedAssist && !s.watchOnly && s.h != nil && s.h.localAssistance && !s.h.webInvite
}

// Snapshot on the handshake/video worker: timing, pacing and mouse state
// must never be read by the asynchronous writer.
func (s *session) encoderReport(name string) (payload []byte, profile videoProfile, relativeDisplay uint32) {
	var pi ident.PeerInfo
	if s.desktop != nil {
		pi = s.desktop.identity
	} else {
		pi = ident.SelfPeer()
		if s.limitedAssist {
			pi.DeviceID = s.lanDeviceID
		}
		pi.Transport = transportOf(s.c.RemoteAddr())
		pi.Encryption = "无"
	}
	return s.marshalEncoderReport(name, pi)
}

func (s *session) marshalEncoderReport(name string, pi ident.PeerInfo) ([]byte, videoProfile, uint32) {
	p := s.activeProfile()
	pi.ActiveVideoFPS, pi.ActiveVideoKbps = uint32(p.fps), uint32(p.kbps)
	pi.DisplayRefreshHz = s.displayRefreshHz
	// Advertise the cadence ceiling this build accepts. Each request is still
	// clamped to the selected display mode and to the encoder that opened.
	pi.MaxQualityFPS = proto.MaxQualityFPS
	if s.desktop != nil {
		pi.RelayMaxKbps = s.desktop.relayMaxKbps
	}
	pi.Encoder = name
	// Never inherit a tail from the identity. Every encoder restart sets
	// needsIDR until a complete new keyframe has replaced the previous tail.
	pi.VideoTailV1 = 0
	pi.PublicVideoV1 = s.supportsPublicVideo()
	pi.VideoRepairV1 = s.repair != nil && s.allowVideoTail()
	if (s.allowVideoTail() || s.publicTailEnabled()) && !s.needsIDR {
		pi.VideoTailV1 = s.videoTailV1
	}
	pi.VideoRatesV1, pi.CaptureFPS10, pi.EncodeFPS10 = s.ratesReady, s.captureFPS10, s.encodeFPS10
	if s.ratesReady && s.videoTiming != nil {
		pi.VideoWriteP95US = s.videoTiming.writeP95
		if s.pacing.tracking() {
			pi.CaptureWriteP95US = s.videoTiming.totalP95
		}
	}
	pi.QualityControlV1 = !s.watchOnly
	pi.QualitySettingsV1 = !s.watchOnly
	pi.DisplaySwitchV1 = s.displaySwitchV1
	pi.StreamSizeV1 = s.supportsStreamSize()
	pi.TerminalMuxV1 = s.supportsTerminalMux()
	// Never inherit a binding from the identity or label another output with it.
	pi.DisplaySwitchID, pi.CaptureDisplay = 0, 0
	if s.displaySwitchV1 && s.ackedSwitchID != 0 && s.ackedDisplay == s.dispIdx {
		pi.DisplaySwitchID, pi.CaptureDisplay = s.ackedSwitchID, uint32(s.dispIdx+1)
	}
	pi.SmartMouseV1 = s.smartMouse && !s.watchOnly
	pi.TextInputV1 = !s.watchOnly && (s.h == nil || !s.h.webInvite)
	pi.GameLayoutV1 = pi.SmartMouseV1 && s.desktop != nil
	if pi.SmartMouseV1 && s.mouseScene.relative {
		pi.RelativeDisplay = uint32(s.dispIdx + 1)
		if s.gameLayout.Load() {
			pi.GameTag = s.mouseScene.tag
		}
	}
	pi.AppWindowsV1 = s.apps != nil && s.desktop == nil
	pi.AppWindowPartsV1 = s.apps != nil && s.desktop != nil
	pi.LimitedAssist = s.limitedAssist
	jb, err := json.Marshal(pi)
	if err != nil {
		return nil, p, 0
	}
	return proto.Blob(jb), p, pi.RelativeDisplay
}

// Handshake, encoder/profile changes and mouse hints are synchronous. Only
// their successful writes may acknowledge state or renew the mouse lease.
func (s *session) reportEncoder(name string) {
	payload, p, display := s.encoderReport(name)
	if payload == nil {
		return
	}
	if err := s.send(proto.CtrlPeerInfo, payload); err != nil {
		log.Printf("send peer info: %v", err)
		return
	}
	s.reportedProfile = p
	s.mouseScene.reported = display
	s.mouseScene.sent = time.Now()
}

func (s *session) updateVideoReport(now time.Time, captured, out uint64) {
	ratesDue := s.sampleVideoRates(now, captured, out)
	if s.lastEncoder == "" {
		return
	}
	if s.reportedProfile != s.activeProfile() || s.updateMouseScene(now) {
		s.reportEncoder(s.lastEncoder)
		return
	}
	if !ratesDue || s.stop.Load() {
		return
	}
	payload, _, _ := s.encoderReport(s.lastEncoder)
	// Reserve the writer before dispatch: no queue, and a newer state change
	// cannot overtake this snapshot even if the goroutine starts late.
	if payload == nil || !s.wmu.TryLock() {
		return
	}
	s.rateWrites.Go(func() {
		defer s.wmu.Unlock()
		_ = s.sendLocked(proto.CtrlPeerInfo, payload)
	})
}

// announceLoop 每 2 秒向局域网广播一次自身信息，供客户端「我的设备」页自动发现。
func announceLoop(ctrlPort int, h *Host) {
	host, _ := os.Hostname()
	name := host
	if name == "" {
		name = "OpenGV-Host"
	}
	conn, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.IPv4bcast, Port: proto.PortDisc})
	if err != nil {
		log.Printf("announce disabled: %v", err)
		return
	}
	defer conn.Close()
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		w, hgt := 0, 0
		h.mu.Lock()
		if h.displayIdx >= 0 && h.displayIdx < len(h.displays) {
			w, hgt = int(h.displays[h.displayIdx].Width), int(h.displays[h.displayIdx].Height)
		}
		n := len(h.displays)
		h.mu.Unlock()
		msg := fmt.Sprintf("%s|%s|%d|%dx%d|%d|%s", proto.DiscMagic, name, ctrlPort, w, hgt, n, ident.AppVersion)
		if h.enabled.Load() {
			_ = conn.SetWriteDeadline(time.Now().Add(250 * time.Millisecond))
			_, _ = conn.Write([]byte(msg))
		}
		select {
		case <-h.done:
			return
		case <-tick.C:
		}
	}
}

// Options 是被控端服务启动参数；零值取默认端口。
type Options struct {
	PortCtrl, PortVideo, PortAudio int
	Password                       string // "" = 临时随机密码；"-" = 每次需人工同意的免密协助
	Bitrate, Fps                   int
	DisplayIdx                     int
	Confirm                        bool // 所有连接都需被控端人工确认（远程协助模式）
	WithUI                         bool // 独立被控端窗口（嵌入主程序时为 false，由主程序喂 UI 事件）
	acquireAssistance              func() (func(), error)
	assistanceDeviceID             func() string
	webInvite                      bool
}

func (o *Options) defaults() {
	if o.PortCtrl == 0 {
		o.PortCtrl = proto.PortCtrl
	}
	if o.PortVideo == 0 {
		o.PortVideo = proto.PortVideo
	}
	if o.PortAudio == 0 {
		o.PortAudio = proto.PortAudio
	}
	if o.Bitrate == 0 {
		o.Bitrate = 25000
	}
	if o.Fps == 0 {
		o.Fps = 60
	}
}

// Start starts the standalone or legacy embedded receiver.
func Start(o Options) (*Host, error) {
	o.defaults()
	return startHost(o, netip.Addr{}, false)
}

func startHost(o Options, bind netip.Addr, localAssist bool) (*Host, error) {
	if len(o.Password) > 63 {
		return nil, fmt.Errorf("访问密码最多 63 字节")
	}
	if !hostRunning.CompareAndSwap(false, true) {
		return nil, fmt.Errorf("the receiver is already running in this process")
	}
	h := &Host{localAssistance: localAssist, webInvite: o.webInvite, acquireAssist: o.acquireAssistance, assistDeviceID: o.assistanceDeviceID,
		done: make(chan struct{}), conns: make(map[*net.TCPConn]struct{})}
	started := false
	defer func() {
		if !started {
			h.closeListeners()
			hostRunning.Store(false)
		}
	}()
	h.enabled.Store(true)
	h.bitrate.Store(int32(o.Bitrate))
	h.maxBitrate.Store(int32(o.Bitrate))
	h.fps.Store(int32(o.Fps))
	h.displayIdx = o.DisplayIdx
	h.confirmAll = o.Confirm
	switch o.Password {
	case "-":
		h.noAuth = true
	case "":
		n, err := rand.Int(rand.Reader, big.NewInt(900000))
		if err != nil {
			return nil, fmt.Errorf("generate access password: %w", err)
		}
		h.password = fmt.Sprintf("%06d", 100000+n.Int64())
	default:
		h.password = o.Password
	}

	if localAssist {
		h.assistPrefixes = lanPrefixes()
	} else {
		winapi.Init()
		winapi.TouchInit()
	}
	if err := h.listen(bind, o); err != nil {
		return nil, err
	}
	h.refreshDisplays()
	if len(h.displays) == 0 {
		return nil, ErrNoActiveDisplay
	}
	log.Printf("Displays available: %d", len(h.displays))
	for _, d := range h.displays {
		log.Printf("  #%d %-14s %dx%d at (%d,%d) rot=%d primary=%d",
			d.ID, d.Name, d.Width, d.Height, d.X, d.Y, d.Rotation, d.Primary)
	}

	if err := media.StartFoundation(); err != nil {
		return nil, err
	}

	// 4K@120 每帧上百分片，默认 64KB 收发缓冲远不够，直接拉到 8MB
	_ = h.vid.SetReadBuffer(8 << 20)
	_ = h.vid.SetWriteBuffer(8 << 20)
	_ = h.aud.SetReadBuffer(8 << 20)
	_ = h.aud.SetWriteBuffer(8 << 20)

	ctrlPort := h.ctrlLn.Addr().(*net.TCPAddr).Port
	if !bind.IsLoopback() {
		h.workers.Go(func() { announceLoop(ctrlPort, h) })
	}
	srv := &svc.Server{Password: h.password, Log: log, Allow: h.auxiliaryAllowed}
	if o.WithUI {
		go h.startUI(ctrlPort)
	}
	log.Printf("OpenGV Host listening on %s (local assistance=%v)", h.ctrlLn.Addr(), localAssist)
	h.workers.Go(func() { h.acceptLoop(srv) })
	started = true
	return h, nil
}

func (h *Host) acceptLoop(srv *svc.Server) {
	for {
		conn, err := h.ctrlLn.AcceptTCP()
		if err != nil {
			select {
			case <-h.done:
				return
			case <-time.After(200 * time.Millisecond):
				log.Printf("accept: %v", err)
				continue
			}
		}
		if !h.permitsPeer(conn) || !h.track(conn) {
			_ = conn.Close()
			continue
		}
		_ = conn.SetNoDelay(true)
		var head [4]byte
		_ = conn.SetReadDeadline(time.Now().Add(controlAuthTimeout))
		if _, err := io.ReadFull(conn, head[:]); err != nil {
			h.release(conn)
			continue
		}
		typ := binary.LittleEndian.Uint32(head[:])
		if typ == svc.Magic {
			if !h.auxiliaryAllowed() {
				h.release(conn)
				continue
			}
			go func() {
				defer h.release(conn)
				srv.ServeConnAfterMagic(conn)
			}()
			continue
		}
		h.handle(conn, typ)
		h.release(conn)
	}
}

// Main 是独立 ogv-host 进程的入口：解析命令行后启动带被控端窗口的服务。
func Main() {
	portCtrl := flag.Int("port", proto.PortCtrl, "control TCP port")
	portVideo := flag.Int("video-port", proto.PortVideo, "video UDP port")
	portAudio := flag.Int("audio-port", proto.PortAudio, "audio UDP port")
	pw := flag.String("password", "", "访问密码；- 表示须本机确认的免密协助")
	bitrate := flag.Int("bitrate", 25000, "初始码率 kbps")
	fps := flag.Int("fps", 60, "目标帧率")
	dispIdx := flag.Int("display", 0, "默认推流的显示器序号")
	confirm := flag.Bool("confirm", false, "所有连接都需被控端人工确认（远程协助模式）")
	punch := flag.Bool("desktop-punch", false, "接受公网桌面对端发起的 P2P 打洞（默认关闭，失败留在 ICE）")
	flag.Parse()
	EnablePunch(*punch)
	if _, err := Start(Options{
		PortCtrl: *portCtrl, PortVideo: *portVideo, PortAudio: *portAudio,
		Password: *pw, Bitrate: *bitrate, Fps: *fps, DisplayIdx: *dispIdx,
		Confirm: *confirm, WithUI: true,
	}); err != nil {
		log.Printf("%v", err)
		os.Exit(1)
	}
	select {}
}

func (h *Host) handle(c net.Conn, typ uint32) {
	var release func()
	var active *AssistanceSession
	defer func() {
		_ = c.Close()
		if release != nil {
			release()
		}
		if active != nil {
			h.activeAssist.CompareAndSwap(active, nil)
		}
	}()
	watchOnly := typ == proto.CtrlWatchHello
	if typ != proto.CtrlHello && !watchOnly {
		return
	}
	if c.SetDeadline(time.Now().Add(controlAuthTimeout)) != nil {
		return
	}
	verB, err := proto.ReadN(c, 4)
	if err != nil {
		return
	}
	clientVer := binary.LittleEndian.Uint32(verB)
	// This reply confirms the requested read-only mode, not authorization.
	// Send it before requesting a password so a viewer never falls back.
	if (watchOnly || h.localAssistance) && clientVer != proto.ProtoVersion {
		return
	}
	if watchOnly && proto.WriteMsg(c, proto.CtrlWatchReady, nil) != nil {
		return
	}
	if !h.authenticateControl(c, watchOnly, func() bool {
		if h.acquireAssist == nil {
			return true
		}
		lease, err := h.acquireAssist()
		if err != nil || h.webInvite && lease == nil {
			return false
		}
		release = lease
		return true
	}) {
		return
	}
	selectTimeout := 20 * time.Second
	if h.webInvite {
		// The private adapter waits for the authenticated, ICE-complete offer
		// before selecting a display. Consent is already bound to this socket.
		selectTimeout = 90 * time.Second
	}
	if c.SetDeadline(time.Now().Add(selectTimeout)) != nil {
		return
	}
	log.Printf("Client authenticated")
	peerLabel := c.RemoteAddr().String()
	if watchOnly {
		peerLabel += "（仅观看）"
	}
	var assistDone <-chan struct{}
	var lanDeviceID string
	if h.localAssistance {
		if h.assistDeviceID != nil {
			lanDeviceID = h.assistDeviceID()
		}
		// Publish before display negotiation, so local stop works even before capture.
		active = &AssistanceSession{Peer: c.RemoteAddr().String(), WatchOnly: watchOnly,
			Started: time.Now(), conn: c, done: make(chan struct{})}
		assistDone = active.done
		h.activeAssist.Store(active)
	}

	// 1.5) 主机名：客户端标题栏显示设备名（UU 风格）
	if hn, herr := os.Hostname(); herr == nil {
		if err := proto.WriteMsg(c, proto.CtrlHostInfo, proto.Blob([]byte(hn))); err != nil {
			return
		}
	}

	// 2) 显示器列表 + 选择
	h.refreshDisplays()
	h.mu.Lock()
	displays := append([]media.Display(nil), h.displays...)
	h.mu.Unlock()
	descs := make([]proto.DisplayDesc, 0, len(displays))
	for _, d := range displays {
		descs = append(descs, proto.DisplayDesc{
			ID: d.ID, X: d.X, Y: d.Y, Width: d.Width, Height: d.Height,
			Rotation: d.Rotation, Primary: d.Primary, Name: d.Name,
		})
	}
	if err := proto.WriteMsg(c, proto.CtrlDisplayList, proto.DisplayList(descs)); err != nil {
		return
	}
	if len(displays) == 0 {
		log.Printf("%v", ErrNoActiveDisplay)
		return // the empty list was sent; do not wait for a selection
	}
	sel := h.displayIdx
	// 显示器选择之前，新协议客户端会先送来身份信息（CtrlClientInfo）
	var cliInfo ident.PeerInfo
	for {
		t, err := proto.ReadType(c)
		if err != nil {
			return
		}
		if t == proto.CtrlClientInfo {
			jb, err := proto.ReadBlob(c, 8192)
			if err != nil {
				return
			}
			if json.Unmarshal(jb, &cliInfo) == nil {
				log.Printf("Client device: %s (%s, v%s, id=%s)", cliInfo.DeviceName, cliInfo.OS, cliInfo.Version, cliInfo.DeviceID)
			}
			continue
		}
		if t == proto.CtrlSelectDisplay {
			b, err := proto.ReadN(c, 4)
			if err != nil {
				return
			}
			sel = int(binary.LittleEndian.Uint32(b))
		} else if watchOnly {
			return
		} else {
			log.Printf("Client sent no display selection (type=%d), using default %d", t, sel)
		}
		break
	}
	if h.localAssistance && !cliInfo.MediaBindingV1 {
		return // the embedded receiver never uses a legacy UDP registration
	}
	if !h.localAssistance {
		if cliInfo.DeviceName != "" {
			peerLabel = cliInfo.DeviceName + " " + peerLabel
		}
		h.setPeer(peerLabel, true)
		defer h.setPeer("", false)
	}

	if sel < 0 || sel >= len(displays) {
		sel = 0
	}
	disp := displays[sel]
	log.Printf("Streaming display #%d (%s %dx%d)", sel, disp.Name, disp.Width, disp.Height)

	if !captureRunning.CompareAndSwap(false, true) {
		return
	}
	defer captureRunning.Store(false)
	defer h.preserveVideoDefaults()() // last media action before releasing the capture lease

	// The handshake creates the pipeline in the MTA. After startup, the
	// video worker is its sole user; teardown joins it before closing it.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	closeCOM, err := media.OpenCOM()
	if err != nil {
		log.Printf("open capture COM: %v", err)
		return
	}
	defer closeCOM()
	s := &session{
		h: h, c: c, dispIdx: sel, devName: disp.DeviceName,
		displays: displays, displaySwitchV1: cliInfo.DisplaySwitchV1, watchOnly: watchOnly,
		clipboardTextOnly: cliInfo.ClipboardTextOnly,
		smartMouse:        cliInfo.SmartMouseV1 && !watchOnly && !h.webInvite,
		inputLocalDone:    assistDone,
		limitedAssist:     h.localAssistance,
		lanDeviceID:       lanDeviceID,
		modeCh:            make(chan [3]uint32, 4),
		dispCh:            make(chan proto.DisplaySwitchRequest, 4),
		heldKey:           make(map[heldKeyID]heldKey),
		heldBtn:           make(map[int]bool),
	}
	s.enableRepair(cliInfo, c.RemoteAddr())
	s.gameLayout.Store(cliInfo.GameLayoutV1 && cliInfo.SmartMouseV1 && !watchOnly && !h.webInvite)
	if !watchOnly && !h.webInvite {
		s.codecMask = cliInfo.DesktopCodecsV1 & 3
	}
	if s.allowAppWindows(cliInfo.AppWindowsV1) && winapi.WindowCaptureSupported() {
		s.apps = newAppWindowHub()
		s.inputPeerDone = s.apps.done // fence in-flight window input when the control reader exits
	}
	defer s.closePipeline()
	defer s.stopInput()
	defer s.watchInputStop()()
	if h.webInvite && cliInfo.Invite1080p60 {
		s.inviteTier = proto.Invite1080p60
		settings := s.inviteTier.Settings()
		s.publishProfile(videoProfile{int32(settings.FPS), int32(settings.Kbps)})
		h.maxBitrate.Store(int32(settings.Kbps))
	}
	if err := s.openPipeline(disp.DeviceName); err != nil {
		log.Printf("%v", err)
		return
	}
	s.setActiveDisplay(sel, disp)

	var binding proto.MediaBinding
	if cliInfo.MediaBindingV1 {
		binding, err = proto.NewMediaBinding()
		if err != nil {
			log.Printf("generate media binding: %v", err)
			return
		}
	} else {
		// Only legacy peers need to discard queued registrations before we
		// announce the ports. The drain has a fixed time and packet budget.
		drainUDP(h.vid)
		drainUDP(h.aud)
	}
	si := proto.ServerInfo{
		VideoPort: uint32(h.vid.LocalAddr().(*net.UDPAddr).Port), AudioPort: uint32(h.aud.LocalAddr().(*net.UDPAddr).Port),
		Width: uint32(s.capW), Height: uint32(s.capH),
		FPS: uint32(h.fps.Load()), BitrateKbps: uint32(h.bitrate.Load()),
	}
	if err := proto.WriteMsg(c, proto.CtrlServerInfo, si.Marshal()); err != nil {
		return
	}
	if binding != (proto.MediaBinding{}) && proto.WriteMsg(c, proto.CtrlMediaBinding, binding[:]) != nil {
		return
	}
	avcc := s.enc.AVCC()
	if err := proto.WriteMsg(c, proto.CtrlVideoCodecData, proto.Blob(avcc)); err != nil {
		return
	}
	// 身份信息首报（必须在 ServerInfo/CodecData 之后，否则客户端握手报错）；
	// 编码器路径在 videoLoop 首帧时再精确更新。
	s.reportEncoder("H.264 · Media Foundation")
	log.Printf("Client connected: %s (protocol %d)", c.RemoteAddr(), clientVer)

	peer, ok := c.RemoteAddr().(*net.TCPAddr)
	if !ok {
		return
	}
	deadline := time.Now().Add(10 * time.Second)
	vc, ac := make(chan *net.UDPAddr, 1), make(chan *net.UDPAddr, 1)
	go func() { vc <- readMediaRegistration(h.vid, peer, binding, proto.PunchVideo, deadline, assistDone) }()
	go func() { ac <- readMediaRegistration(h.aud, peer, binding, proto.PunchAudio, deadline, assistDone) }()
	s.vidAddr, s.audAddr = <-vc, <-ac
	if s.vidAddr == nil || s.audAddr == nil || c.SetDeadline(time.Time{}) != nil {
		return
	}

	var workers sync.WaitGroup
	if s.initClipboard(&nativeClipboardOps) {
		workers.Go(s.clipLoop)
	}
	workers.Go(s.videoLoop)
	if s.repair != nil {
		workers.Go(func() { s.sendRepairs(s.h.vid.WriteToUDP) })
	}
	h.startSessionAudio(&workers, s.audioLoop)
	defer s.closeTools()
	if s.apps != nil {
		workers.Go(s.serveAppWindows)
	}
	s.controlLoop()
	if s.apps != nil {
		close(s.apps.done)
	}
	s.stopRepairs()
	s.finishStreaming(func() { _ = c.Close() }, workers.Wait)
	log.Printf("Session closed, waiting for next client...")
}

func drainUDP(c *net.UDPConn) {
	deadline := time.Now().Add(5 * time.Millisecond)
	if c.SetReadDeadline(deadline) != nil {
		return
	}
	// Read the whole datagram so a truncated UDP message is never mistaken
	// for a registration, and large packets don't abort a Windows read.
	buf := make([]byte, 65536)
	for n := 0; n < 256 && time.Now().Before(deadline); n++ {
		if _, _, err := c.ReadFromUDP(buf); err != nil {
			return
		}
	}
}

func readMediaRegistration(c *net.UDPConn, peer *net.TCPAddr, binding proto.MediaBinding, marker byte, deadline time.Time, done <-chan struct{}) *net.UDPAddr {
	buf := make([]byte, 65536)
	for now := time.Now(); now.Before(deadline); now = time.Now() {
		select {
		case <-done:
			return nil
		default:
		}
		until := deadline
		if check := now.Add(150 * time.Millisecond); done != nil && check.Before(until) {
			until = check
		}
		if c.SetReadDeadline(until) != nil {
			return nil
		}
		n, addr, err := c.ReadFromUDP(buf)
		if err != nil {
			if done != nil {
				if timeout, ok := err.(net.Error); ok && timeout.Timeout() {
					continue
				}
			}
			return nil
		}
		if addr.IP.Equal(peer.IP) && (peer.Zone == "" || addr.Zone == peer.Zone) && binding.MatchesPunch(marker, buf[:n]) {
			return addr
		}
	}
	return nil
}

func (s *session) openPipeline(device string) error {
	c, w, h, err := media.OpenCaptureDevice(device)
	if err != nil {
		return err
	}
	encW, encH := w, h
	var fit *webInviteFrames
	var scaler *streamScaler
	if s.h.webInvite {
		d := s.displays[s.dispIdx] // the physical rect to which admitted input will be mapped
		s.h.refreshDisplays()
		if current, ok := s.h.displayByDevice(device); !ok || current != d {
			c.Close()
			return errors.New("invitation display changed during negotiation")
		}
		fit, err = fitWebInviteFrames(w, h, d, s.inviteTier)
		if err != nil {
			c.Close()
			return err
		}
		encW, encH = fit.width, fit.height
		w, h = int(d.Width), int(d.Height) // display refresh is in physical coordinates
	} else {
		encW, encH, scaler = fitStreamCapture(w, h, s.streamTier, c.SetOutputSize)
		if encW == 0 || encH == 0 {
			c.Close()
			return fmt.Errorf("unsupported display size: %d × %d", w, h)
		}
		if scaler != nil {
			log.Printf("Stream fit %dx%d -> %dx%d (GPU: %v)", w, h, encW, encH, scaler.gpu)
		}
	}
	if err := s.openProfileEncoder(encW, encH, s.profileOpener()); err != nil {
		c.Close()
		return err
	}
	s.cap, s.inviteFrames, s.streamScale = c, fit, scaler
	s.displayRefreshHz = 0
	if !s.watchOnly {
		s.displayRefreshHz = selectedRefreshHint(device, w, h, winapi.DisplayCurrent)
	}
	return nil
}

func (s *session) closePipeline() {
	s.resetRepair()
	if s.streamScale != nil {
		s.streamScale.clear()
		s.streamScale = nil
	}
	s.activeCodec, s.codecKey = 0, false
	s.videoTailV1 = 0 // display switch, restore or capture loss; keep frameID continuous
	if s.inviteFrames != nil {
		clear(s.inviteFrames.scratch)
		s.inviteFrames = nil
	}
	s.displayRefreshHz = 0
	if s.enc != nil {
		s.enc.Close()
		s.enc = nil
	}
	if s.cap != nil {
		s.cap.Close()
		s.cap = nil
	}
}

// New LAN controllers have both the final-frame watermark and the
// negotiated repair capability. Without that evidence (including on ICE)
// do not collapse actual pixel changes into a single unreliable datagram.
// Exact repaints can still be suppressed after full-speed refinement.
func (s *session) pacingDamage(activity media.FrameActivity) frameDamage {
	damage := frameDamage{identical: activity.Identical}
	if s.repair != nil && s.allowVideoTail() {
		damage.tiny = activity.TinyRect()
		damage.pointerOnly = activity.Known && activity.Pointer && !activity.NewContent
	}
	return damage
}

func (s *session) videoLoop() {
	s.runVideoLoop(s.configureEncoder, s.restartAtLimit)
}

// Disconnect closes inputLocalDone before control teardown sets stop.
// Watch-only sessions have the same signal. Never wait for input cleanup
// or take a lock shared with a blocked control writer on the video path.
func (s *session) videoStopped() bool {
	if s.stop.Load() || (s.h != nil && s.h.closing.Load()) {
		return true
	}
	select {
	case <-s.inputLocalDone:
		return true
	case <-s.inputPeerDone:
		return true
	default:
		return false
	}
}

func (s *session) closeVideoTransport() {
	// Close without taking wmu: the periodic writer may be blocked in I/O.
	if s.desktop != nil {
		s.desktop.peer.Close()
	} else {
		_ = s.c.Close()
	}
	s.rateWrites.Wait()
}

func (s *session) runVideoLoop(configure, restart func(videoProfile) bool) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer s.closeVideoTransport()
	closeCOM, err := media.OpenCOM()
	if err != nil {
		log.Printf("open video COM: %v", err)
		return
	}
	defer closeCOM()
	defer func() {
		if r := recover(); r != nil {
			log.Printf("Video thread panic: %v", r)
		}
	}()
	s.pacing.start(mediapref.StillPacing(), s.watchOnly, s.h.webInvite)
	if !s.h.webInvite {
		s.videoTiming = new(videoTiming)
	}
	log.Printf("Video thread started (near-static preview=%t)", s.pacing.enabled)
	lastStat := time.Now()
	var lastSwaps uint64
	lastIDR := time.Now()
	var requestedIDR bool
	var invalidCaptures int
	var cadence captureCadence
	var captured, coalesced, replayed, in, out, bytes, sent uint64
	for !s.videoStopped() {
		select {
		case req := <-s.modeCh:
			if s.videoStopped() {
				return
			}
			s.applyMode(req)
			continue
		case req := <-s.dispCh:
			if s.videoStopped() || !s.switchDisplay(req) {
				return
			}
			continue
		default:
		}
		if s.cap == nil || s.enc == nil {
			return
		}
		previousLimit := s.lastRelayLimit
		if !s.refreshRoute(configure, restart) || !s.applyPendingQuality(configure, restart) || s.enc == nil {
			return
		}
		if !s.applyRequestedBitrate(configure, restart) || s.enc == nil {
			return
		}
		if previousLimit != s.lastRelayLimit {
			s.resetVideoRates()
		}
		if s.desktop != nil {
			if link, ok := s.desktop.peer.(interface{ Swaps() uint64 }); ok {
				if swaps := link.Swaps(); swaps != lastSwaps {
					s.resetVideoRates()
					lastSwaps = swaps
				}
			}
		}
		s.updateVideoReport(time.Now(), captured, out)
		// Charge every acquisition attempt, including buffered inputs and dropped
		// outputs. DXGI still decides whether any fresh pixels are available.
		if d := cadence.reserve(time.Now(), s.h.fps.Load()); d > 0 {
			time.Sleep(d)
		}
		if s.videoStopped() {
			return
		}
		var fr media.Frame
		var damage frameDamage
		wait := s.pacing.captureWaitMS(s.needsIDR || requestedIDR || s.requestIDR.Load())
		if s.pacing.enabled {
			var activity media.FrameActivity
			fr, activity = s.cap.NextActivityFrame(wait)
			damage = s.pacingDamage(activity)
		} else {
			fr = s.cap.NextFrame(wait)
		}
		if s.videoStopped() {
			return
		}
		if fr.Lost {
			if s.h.webInvite {
				// Rotation, display coordinates, or the interactive desktop may have
				// changed. A browser invitation cannot renegotiate its input geometry.
				s.stopInput()
				log.Printf("Invitation capture lost; closing this session")
				return
			}
			log.Printf("Capture ACCESS_LOST, reinitializing")
			if !s.reopenCapture(s.devName, 30, 500*time.Millisecond) {
				return
			}
			continue
		}
		requestedIDR = s.requestIDR.take(&s.pacing) || requestedIDR
		now := time.Now()
		fresh := s.streamScale.accepts(fr)
		// Don't coalesce the first BGRA acquisition after losing the NVENC
		// surface. It may be the last desktop update before a long idle.
		needKey := requestedIDR || s.needsIDR || fresh && s.nvenc && !fr.NV12
		if fresh {
			captured++
		}
		if s.pacing.tracking() && !fresh && !fr.Timeout {
			// A non-timeout failure invalidates LastFrame. An owed update
			// cannot wait for a repaint that might never come. Recreate
			// duplication and obtain a fresh IDR, never replay stale pixels.
			invalidCaptures++
			if invalidCaptures > 2 || !s.reopenCapture(s.devName, 3, 100*time.Millisecond) {
				log.Printf("Capture could not restore the final picture")
				return
			}
			requestedIDR = true
			continue
		}
		input := s.videoInteraction(damage)
		periodic := s.periodicKeyDue(now, lastIDR, damage, input)
		forceKey := needKey || periodic
		choice := s.pacing.choose(now, fresh, fr.Timeout, damage, input, needKey, periodic)
		if fresh && s.pacing.pending && s.pacing.tracking() && s.videoTiming != nil {
			s.videoTiming.capture(s.pacing.latest, now)
		}
		switch choice {
		case skipFrame:
			if fresh {
				coalesced++
			}
			continue
		case recoverFrame:
			log.Printf("Video tail retries exhausted, requesting IDR")
			requestedIDR, forceKey = true, true
			fallthrough
		case replayFrame:
			// Never save a borrowed pointer in Go or use the previous display.
			fr = s.cap.LastFrame()
			if s.videoStopped() {
				return
			}
			if !s.streamScale.accepts(fr) {
				continue
			}
			s.pacing.cached(now)
			replayed++
		}
		in++
		nal, outputSeq := s.encodeVideo(fr, forceKey)
		if s.videoStopped() {
			return
		}
		if len(nal) == 0 {
			continue
		}
		key := proto.HasAnnexBIDR(nal)
		if s.nvenc && s.activeCodec != 0 {
			key = s.codecKey
			nal = proto.PackVideo(s.activeCodec, key, nal)
		}
		if s.needsIDR && !key { // every new decoder boundary begins at a real IDR
			continue
		}
		name := "H.264 · NVENC"
		if s.activeCodec == proto.AV1 {
			name = "AV1 · NVENC"
		} else if s.activeCodec == proto.HEVC {
			name = "H.265 · NVENC"
		}
		if !s.nvenc || !fr.NV12 {
			name = "H.264 · MF 软件"
			if s.enc.HardwareMFT() {
				name = "H.264 · MF 硬件"
			}
		}
		if name != s.lastEncoder {
			s.videoTailV1 = 0
			s.lastEncoder = name
			log.Printf("Video encoder producing frames: %s", name)
			s.reportEncoder(name)
		}
		out++
		bytes += uint64(len(nal))
		var writeStart time.Time
		if s.videoTiming != nil {
			writeStart = time.Now()
		}
		if key {
			s.resetRepair() // never replay the preceding reference chain
		}
		if s.sendFragments(nal) {
			if s.videoTiming != nil {
				s.videoTiming.written(outputSeq, writeStart, time.Now())
			}
			sent++
			s.encBytes.Add(uint64(len(nal)))
			if key {
				s.pacing.keyWritten()
				s.needsIDR, requestedIDR = false, false
				invalidCaptures = 0
				lastIDR = time.Now()
				if !s.idrSeen {
					s.idrSeen = true
					log.Printf("First keyframe sent (frame %d, %d bytes)", out, len(nal))
				}
			}
			if !s.pacing.written(outputSeq) {
				log.Printf("Video coalescing disabled: encoder output has no usable capture tag; requesting IDR")
				requestedIDR = true
			}
		} else {
			requestedIDR = true // a partial or backpressured frame is not confirmed
		}
		if time.Since(lastStat) > 3*time.Second {
			lastStat = time.Now()
			log.Printf("Video encode (totals): capture=%d skip=%d cached=%d in=%d out=%d sent=%d bytes=%d", captured, coalesced, replayed, in, out, sent, bytes)
		}

	}
}

// An AVC-only request can reopen NVENC directly, bypassing encoderBoundary.
// Don't publish rates under the old codec while waiting for the new IDR.
func (s *session) prepareAVCRestart() bool {
	if !s.nvenc || s.activeCodec == 0 || !s.onlyAVC.Load() {
		return false
	}
	s.resetNVCodec()
	return true
}

func (s *session) resetNVCodec() {
	s.nvenc, s.nvencTried, s.needsIDR, s.codecKey = false, false, true, false
	s.activeCodec, s.idrSeen = 0, false
	// This frame was already acquired before the switch was observed. Give
	// it a fresh tag; neither the old stream's receipt nor the old pending
	// tail may qualify the new encoder.
	s.pacing.newSource()
	s.pacing.cached(time.Now())
	s.lastEncoder = ""
	s.videoTailV1 = 0
	s.resetRepair()
	s.resetVideoRates()
}

// Called after closing NVENC, including when an AVC-only restart could not
// open its replacement. The standby MFT may have rejected the last profile.
func (s *session) fallbackToMF(open openVideoEncoder) bool {
	s.nvenc, s.activeCodec, s.codecKey = false, 0, false
	s.lastEncoder, s.videoTailV1 = "", 0
	s.pacing.disable()
	if s.fallbackDirty {
		if !s.reopenEncoder(s.activeProfile(), false, open) {
			return false
		}
	} else {
		s.encoderBoundary()
	}
	s.nvencTried = true // stay on MF until the next encoder reopen
	return true
}

func (s *session) prepareAVCRestartForFrame(fr media.Frame) bool {
	return fr.NV12 && s.prepareAVCRestart()
}

// encodeVideo returns the capture sequence attributed to this output, never
// the sequence merely offered on this call. Compatibility paths do not tag.
func (s *session) encodeVideo(fr media.Frame, forceKey bool) ([]byte, uint64) {
	if scale := s.streamScale; scale != nil {
		if scale.width != s.capW || scale.height != s.capH {
			return nil, 0
		}
		fr = scale.fit(fr)
		if fr.P == nil {
			return nil, 0
		}
	}
	// BGRA means conversion failed: there is no current registered texture
	// to restart on, even if an AVC-only request arrived on this frame.
	restartCodec := s.prepareAVCRestartForFrame(fr) || s.preparePublicCodec(fr)
	if restartCodec {
		media.NvencClose()
		forceKey = true
	}
	if s.h != nil && s.h.webInvite {
		fr = s.inviteFrames.fit(fr)
		if fr.P == nil {
			return nil, 0
		}
	} else if fr.NV12 && !s.nvencTried {
		s.nvencTried = true
		s.activeCodec = 0
		for _, codec := range []byte{proto.AV1, proto.HEVC, 0} {
			if codec != 0 && (s.codecMask&codec == 0 || s.onlyAVC.Load()) {
				continue
			}
			if media.NvencOpenFormat(int(s.h.fps.Load()), int(s.h.bitrate.Load()), codec) {
				s.nvenc, s.activeCodec = true, codec
				s.pacing.useNVENC()
				break
			}
		}
		if s.nvenc {
			log.Printf("Video path: NVENC (registered NV12 texture)")
		} else {
			log.Printf("NVENC unavailable: %s (using selected MF encoder)", media.NvencErr())
		}
	}
	if s.nvenc && fr.NV12 {
		var tag uint64
		if s.pacing.enabled {
			tag = s.pacing.latest
		}
		nal, key, status, seq := media.NvencEncodeTracked(forceKey, tag)
		s.codecKey = key
		if status >= 0 {
			return nal, seq
		}
		log.Printf("NVENC encode failed: %s", media.NvencErr())
	}
	if s.nvenc || restartCodec || s.fallbackDirty {
		// New encoder, new reference chain. Never feed a stale NV12 texture
		// or send MF inter frames against the preceding NVENC stream.
		if s.nvenc {
			media.NvencClose()
		}
		if !s.fallbackToMF(s.profileOpener()) {
			return nil, 0
		}
		forceKey = true
		log.Printf("Switching to MF at an IDR boundary; near-static preview off")
	}
	// A live NVENC fallback may reach this point without a tracked
	// submission. Give the new MFT its own tag, never the old receipt.
	if s.pacing.tracking() && s.pacing.latest == s.pacing.sourceBase {
		s.pacing.cached(time.Now())
	}
	if s.pacing.tracking() && !s.pacing.verified && s.pacing.useLegacyMFT(s.enc.HardwareMFT()) {
		log.Printf("Video tail tracking disabled: software MFT uses original cadence")
	}
	if forceKey {
		s.enc.ForceKeyFrame()
	}
	if s.pacing.tracking() {
		nal, _, seq := s.enc.EncodeTracked(fr, s.pacing.latest)
		return nal, seq
	}
	if fr.NV12 {
		nal, _ := s.enc.EncodeNV12(fr.P, fr.Len)
		return nal, 0
	}
	nal, _ := s.enc.Encode(unsafe.Slice((*byte)(fr.P), fr.Len))
	return nal, 0
}

// Local transport acceptance is not a viewer acknowledgement. The viewer
// still requests an IDR on loss; the sender must not retire a dropped tail.
func (s *session) sendFragments(nal []byte) bool {
	if s.desktop != nil {
		if s.videoStopped() {
			return false
		}
		id := s.frameID
		if len(nal) == 0 || !s.desktop.sendVideo(s, nal) || s.videoStopped() {
			return false
		}
		if s.publicTailEnabled() {
			s.videoTailV1 = uint32(id) + 1
		}
		return true
	}
	var write func([]byte, *net.UDPAddr) (int, error)
	if s.h != nil && s.h.vid != nil {
		write = s.h.vid.WriteToUDP
	}
	return s.sendUDPFragments(nal, write)
}

func (s *session) sendUDPFragments(nal []byte, write func([]byte, *net.UDPAddr) (int, error)) bool {
	if s.videoStopped() || len(nal) == 0 || len(nal) > 65535*proto.VideoMTU { // FragCount is uint16
		return false
	}
	id := s.frameID
	s.frameID++
	if s.vidAddr == nil || write == nil {
		return false
	}
	hdr := make([]byte, 10)
	bin := make([]byte, 10+proto.VideoMTU)
	count := (len(nal) + proto.VideoMTU - 1) / proto.VideoMTU
	// 4K@120 一帧上百个分片，一口气写完会在接收端造成突发丢包。
	// 每 16 片让出 1ms，把一帧铺开到帧间隔里（pacing）。
	burst := 16
	if count <= 32 {
		burst = count + 1
	}
	for i := 0; i < count; i++ {
		if i > 0 && i%burst == 0 {
			if s.videoStopped() {
				return false
			}
			time.Sleep(time.Millisecond)
		}
		off := i * proto.VideoMTU
		chunk := len(nal) - off
		if chunk > proto.VideoMTU {
			chunk = proto.VideoMTU
		}
		binary.LittleEndian.PutUint16(hdr[0:], proto.VideoMagic)
		binary.LittleEndian.PutUint16(hdr[2:], id)
		binary.LittleEndian.PutUint16(hdr[4:], uint16(i))
		binary.LittleEndian.PutUint16(hdr[6:], uint16(count))
		binary.LittleEndian.PutUint16(hdr[8:], uint16(chunk))
		copy(bin[:10], hdr)
		copy(bin[10:10+chunk], nal[off:off+chunk])
		// Check after pacing, immediately before each write. A datagram
		// already past this check cannot be recalled.
		if s.videoStopped() {
			return false
		}
		if n, err := write(bin[:10+chunk], s.vidAddr); err != nil || n != 10+chunk {
			return false
		}
	}
	// Revocation during the final write must not publish a tail or repair.
	if s.videoStopped() {
		return false
	}
	if s.allowVideoTail() {
		s.videoTailV1 = uint32(id) + 1 // widen before adding: 65535 maps to 65536
		if s.repair != nil {
			s.repair.cache.remember(id, nal, time.Now())
		}
	}
	return true
}

// The web video protocol still registers the authenticated audio port, but it
// never consumes audio. Do not open WASAPI, encode, or send any audio samples.
func (h *Host) startSessionAudio(workers *sync.WaitGroup, run func()) {
	if !h.webInvite {
		workers.Go(run)
	}
}

func (s *session) audioLoop() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	closeCOM, err := media.OpenCOM()
	if err != nil {
		log.Printf("open audio COM: %v", err)
		return
	}
	defer closeCOM()
	lb, err := media.OpenLoopback()
	if err != nil {
		log.Printf("No loopback audio (no playback device?): %v", err)
		return
	}
	defer lb.Close()
	log.Printf("Loopback audio: %d Hz", lb.Rate())
	enc := codec.NewEncoder()
	pkt := make([]byte, 6+codec.PacketSize)
	frames := codec.BlockSamples
	log.Printf("Audio block: %d samples ADPCM 4bit (~%dkbps)", frames, 48*2*4/1)
	for !s.stop.Load() {
		pcm := lb.Read(frames)
		if len(pcm) < frames*2 {
			continue
		}
		data := enc.EncodePacket(pcm[:frames*2])
		if len(data) == 0 {
			continue
		}
		binary.LittleEndian.PutUint16(pkt[0:], proto.AudioMagic)
		binary.LittleEndian.PutUint16(pkt[2:], s.seq)
		binary.LittleEndian.PutUint16(pkt[4:], uint16(len(data)))
		s.seq++
		copy(pkt[6:], data)
		if s.desktop != nil {
			s.desktop.sendAudio(pkt[:6+len(data)])
		} else if s.audAddr != nil {
			_, _ = s.h.aud.WriteToUDP(pkt[:6+len(data)], s.audAddr)
		}
	}
}

func (s *session) applyMode(req [3]uint32) {
	w, hgt, hz := req[0], req[1], req[2]
	if w == 0 && hgt == 0 {
		log.Printf("Display mode restore requested")
	} else {
		log.Printf("Display mode request %dx%d@%d", w, hgt, hz)
	}
	res := winapi.DisplayMode(s.devName, int(w), int(hgt), int(hz))
	if res != 0 {
		winapi.DisplayResync(s.devName)
		res = winapi.DisplayMode(s.devName, int(w), int(hgt), int(hz))
	}
	curW, curH, curHz, ok := winapi.DisplayCurrent(s.devName)
	if !ok {
		curW, curH, curHz = int(w), int(hgt), int(hz)
	}
	payload := make([]byte, 16)
	binary.LittleEndian.PutUint32(payload[0:], uint32(int32(res)))
	binary.LittleEndian.PutUint32(payload[4:], uint32(curW))
	binary.LittleEndian.PutUint32(payload[8:], uint32(curH))
	binary.LittleEndian.PutUint32(payload[12:], uint32(curHz))
	_ = s.send(proto.CtrlDisplayModeOK, payload)
	log.Printf("Display mode request %dx%d@%d -> %d (now %dx%d@%d)", w, hgt, hz, res, curW, curH, curHz)
	if res == 0 {
		s.h.refreshDisplays()
		if !s.reopenCapture(s.devName, 20, 250*time.Millisecond) {
			return // the video worker closes the control connection on pipeline loss
		}
		if d, ok := s.h.displayByDevice(s.devName); ok {
			s.setActiveDisplay(s.dispIdx, d)
		}
		log.Printf("Capture re-initialized: %dx%d", s.capW, s.capH)
	}
}

// switchDisplay runs on the video worker, between complete UDP frames.
func (s *session) switchDisplay(req proto.DisplaySwitchRequest) bool {
	if req.Tier != 0 {
		return s.switchStreamSize(req)
	}
	status := proto.DisplaySwitchRejected
	if req.Index < uint32(len(s.displays)) && int(req.Index) != s.dispIdx {
		// A display list position is session-local. Recheck the captured DXGI
		// name, not the current enumeration position or the friendly label.
		want := s.displays[req.Index].DeviceName
		for _, d := range media.Displays() {
			if d.DeviceName != want || want == "" {
				continue
			}
			if s.reopenCapture(want, 5, 150*time.Millisecond) {
				s.setActiveDisplay(int(req.Index), d)
				status = proto.DisplaySwitchApplied
			} else {
				// The native pipeline is process-wide; restore it before
				// telling the viewer that the old display can still be used.
				if !s.reopenCapture(s.devName, 5, 150*time.Millisecond) {
					return false
				}
				status = proto.DisplaySwitchRestored
			}
			break
		}
	}
	return s.replyDisplaySwitch(req.ID, status)
}

// The video worker publishes the new binding only after the reply is written.
// Rejected requests leave the previous stream and its binding intact.
func (s *session) replyDisplaySwitch(id, status uint32) bool {
	result := proto.DisplaySwitchResult{
		ID: id, Index: uint32(s.dispIdx), Status: status,
		Width: uint32(s.capW), Height: uint32(s.capH), FirstFrame: s.frameID,
	}
	if id != 0 {
		if s.send(proto.CtrlDisplaySwitched, result.Marshal()) != nil {
			return false
		}
	} else if status != proto.DisplaySwitchRejected {
		var legacy [16]byte
		binary.LittleEndian.PutUint32(legacy[4:], result.Width)
		binary.LittleEndian.PutUint32(legacy[8:], result.Height)
		if s.send(proto.CtrlDisplayModeOK, legacy[:]) != nil {
			return false
		}
	}
	if status == proto.DisplaySwitchApplied || status == proto.DisplaySwitchRestored {
		if s.displaySwitchV1 && id != 0 {
			s.ackedSwitchID, s.ackedDisplay = result.ID, int(result.Index)
		} else {
			s.ackedSwitchID, s.ackedDisplay = 0, 0
		}
	}
	return true
}

func (s *session) reopenCapture(device string, attempts int, delay time.Duration) bool {
	s.closePipeline()
	var err error
	for i := 0; i < attempts && !s.videoStopped(); i++ {
		if err = s.openPipeline(device); err == nil {
			return true
		}
		if i+1 < attempts && !s.videoStopped() {
			time.Sleep(delay)
		}
	}
	if err != nil {
		log.Printf("Capture reopen failed: %v", err)
	}
	return false
}

func (s *session) setActiveDisplay(index int, d media.Display) {
	s.dispIdx, s.devName = index, d.DeviceName
	s.mouseScene = desktopMouseScene{reported: s.mouseScene.reported}
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	s.mouseTarget = proto.InputEvent{}
	if !s.inputAllowedLocked() {
		return
	}
	s.inputDisplay = d
	x, y := int(d.X), int(d.Y)
	s.inputAPI().setRect(x, y, x+int(d.Width), y+int(d.Height))
	if s.mouseRelative {
		s.applyMouseClip()
	}
}

func (s *session) setMouseRelative(on bool) {
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	if !s.inputAllowedLocked() || s.mouseRelative == on {
		return
	}
	s.mouseRelative = on
	s.applyMouseClip()
}

// applyMouseClip is called with inputMu held, including during monitor changes.
func (s *session) applyMouseClip() {
	d := s.inputDisplay
	x, y := int(d.X), int(d.Y)
	s.inputAPI().clip(s.mouseRelative, x, y, x+int(d.Width), y+int(d.Height))
}

func (s *session) controlLoop() {
	for {
		typ, err := proto.ReadType(s.c)
		if err != nil {
			log.Printf("Client ctrl closed")
			return
		}
		if s.h != nil && s.h.closing.Load() {
			return
		}
		if s.limitedAssist && !s.watchOnly && !proto.WatchClientControl(typ) {
			switch typ {
			case proto.CtrlVideoAVC, proto.CtrlInputEvent, proto.CtrlTextInput, proto.CtrlStats, proto.CtrlQualityRequest, proto.CtrlQualitySettings, proto.CtrlAppWindowRequest, proto.CtrlVideoRepair, proto.CtrlStreamSize:
			default:
				return
			}
		}
		if s.watchOnly && !proto.WatchClientControl(typ) {
			// Stop before any payload is parsed or a callback touches the host.
			log.Printf("Watch session closed: unexpected control %d", typ)
			return
		}
		switch typ {
		case proto.CtrlAppWindowRequest:
			if s.apps == nil {
				return
			}
			b, err := proto.ReadBlob(s.c, proto.MaxAppWindowRequest)
			if err != nil {
				return
			}
			q, err := proto.ParseAppWindowRequest(b)
			if err != nil || !s.apps.enqueue(q) {
				return
			}
		case proto.CtrlSetMouseMode:
			b, err := proto.ReadN(s.c, 4)
			if err != nil {
				return
			}
			s.setMouseRelative(binary.LittleEndian.Uint32(b) == proto.MouseRelative)

		case proto.CtrlSAS:
			if _, err := proto.ReadN(s.c, 4); err != nil {
				return
			}
			ok := winapi.SendSAS()
			log.Printf("Secure attention sequence: ok=%v", ok)
			pl := make([]byte, 4)
			if ok {
				binary.LittleEndian.PutUint32(pl, 1)
			}
			_ = s.send(proto.CtrlSASResult, pl)

		case proto.CtrlPowerAction:
			b, err := proto.ReadN(s.c, 4)
			if err != nil {
				return
			}
			pl := make([]byte, 4)
			if action, ok := power.Parse(binary.LittleEndian.Uint32(b)); ok {
				if err := power.Request(action); err != nil {
					log.Printf("电源请求执行失败：%v", err)
				} else {
					binary.LittleEndian.PutUint32(pl, 1)
					log.Printf("电源请求已受理：%s（%s）", action.Label(), power.AbortHint)
				}
			}
			_ = s.send(proto.CtrlPowerResult, pl)

		case proto.CtrlTerminalOpen, proto.CtrlTerminalInput, proto.CtrlTerminalResize,
			proto.CtrlTerminalClose, proto.CtrlPortMapOpen, proto.CtrlPortMapData, proto.CtrlPortMapClose,
			proto.CtrlSvcData:
			b, err := proto.ReadBlob(s.c, 4+toolChunk)
			if err != nil {
				return
			}
			if _, err := s.toolControl(typ, b); err != nil {
				log.Printf("工具通道消息被拒绝：%v", err)
				if typ == proto.CtrlSvcData {
					// 文件传输失败不该拖垮整个桌面会话。
					continue
				}
				return
			}

		case proto.CtrlInputEvent:
			b, err := proto.ReadN(s.c, 20)
			if err != nil {
				return
			}
			e, err := proto.ParseInputEvent(b)
			if err != nil {
				return
			}
			if s.limitedAssist && (e.Type < proto.InMouseAbs || e.Type > proto.InKey) {
				return
			}
			s.applyInput(e)

		case proto.CtrlTextInput:
			if s.h != nil && s.h.webInvite {
				return
			}
			b, err := proto.ReadBlob(s.c, proto.MaxTextInputBytes)
			if err != nil {
				return
			}
			if !proto.ValidTextInput(b) {
				log.Printf("Text input rejected: %d bytes", len(b))
				continue
			}
			s.typeText(string(b))

		case proto.CtrlSelectDisplay:
			b, err := proto.ReadN(s.c, 4)
			if err != nil {
				return
			}
			select {
			case s.dispCh <- (proto.DisplaySwitchRequest{Index: binary.LittleEndian.Uint32(b)}):
			default:
			}
		case proto.CtrlDisplaySwitch, proto.CtrlStreamSize:
			if !s.displaySwitchV1 {
				return
			}
			size, parse := proto.DisplaySwitchRequestSize, proto.ParseDisplaySwitchRequest
			if typ == proto.CtrlStreamSize {
				if !s.supportsStreamSize() {
					return
				}
				size, parse = proto.StreamSizeRequestSize, proto.ParseStreamSizeRequest
			}
			b, err := proto.ReadN(s.c, size)
			if err != nil {
				return
			}
			req, err := parse(b)
			if err != nil {
				return
			}
			select {
			case s.dispCh <- req:
			default:
				return // do not silently drop a request that requires a reply
			}
		case proto.CtrlDisplayMode:
			b, err := proto.ReadN(s.c, 12)
			if err != nil {
				return
			}
			req := [3]uint32{
				binary.LittleEndian.Uint32(b[0:]),
				binary.LittleEndian.Uint32(b[4:]),
				binary.LittleEndian.Uint32(b[8:]),
			}
			select {
			case s.modeCh <- req:
			default:
			}

		case proto.CtrlClipText:
			b, err := proto.ReadBlob(s.c, clipMaxText)
			if err != nil {
				return
			}
			s.applyClipboard(clipData{text: string(b)})
			log.Printf("Clipboard from client: %d bytes", len(b))

		case proto.CtrlClipImage:
			b, err := proto.ReadBlob(s.c, clipMaxPNG)
			if err != nil {
				return
			}
			pix, w, h, derr := codec.DecodePNG(b)
			if derr != nil {
				log.Printf("Clipboard image decode failed: %v", derr)
				break
			}
			s.applyClipboard(clipData{pix: pix, w: w, h: h})
			log.Printf("Clipboard image from client: %dx%d", w, h)

		case proto.CtrlStats:
			b, err := proto.ReadN(s.c, 20)
			if err != nil {
				return
			}
			st, err := proto.ParseStats(b)
			if err != nil {
				return
			}
			s.adaptBitrate(st)

		case proto.CtrlQualityRequest:
			b, err := proto.ReadN(s.c, proto.QualityMessageSize)
			if err != nil || s.queueQuality(b) != nil {
				return
			}

		case proto.CtrlQualitySettings:
			b, err := proto.ReadN(s.c, proto.QualitySettingsSize)
			if err != nil || s.queueQualitySettings(b) != nil {
				return
			}

		case proto.CtrlQuality:
			b, err := proto.ReadN(s.c, 8)
			if err != nil {
				return
			}
			qf := binary.LittleEndian.Uint32(b[0:])
			qb := binary.LittleEndian.Uint32(b[4:])
			s.applyQuality(qf, qb)

		case proto.CtrlPrivacy:
			b, err := proto.ReadN(s.c, 4)
			if err != nil {
				return
			}
			on := binary.LittleEndian.Uint32(b) != 0
			winapi.MonitorPower(!on)
			log.Printf("Privacy mode: display %s", map[bool]string{true: "off", false: "on"}[on])
			pl := make([]byte, 8)
			binary.LittleEndian.PutUint32(pl[0:], 0)
			if on {
				binary.LittleEndian.PutUint32(pl[4:], 1)
			}
			_ = s.send(proto.CtrlPrivacyOK, pl)

		case proto.CtrlVideoAVC:
			if s.codecMask == 0 {
				return
			}
			s.onlyAVC.Store(true)
			s.requestIDR.fromPeer()
		case proto.CtrlVideoRepair:
			if !s.readRepair() {
				return
			}
		case proto.CtrlKeyframe:
			s.requestIDR.fromPeer()

		case proto.CtrlPing:
			if err := s.send(proto.CtrlPong, nil); err != nil {
				return
			}
		}
	}
}

// sampleBandwidth 用编码输出字节算最近一段实际码率（kbps）。
func (s *session) sampleBandwidth() {
	now := time.Now()
	tot := s.encBytes.Load()
	s.bwMu.Lock()
	defer s.bwMu.Unlock()
	// The viewer aggregates up to three sparse intervals and sends no
	// report at all while idle. Do not join loss across a longer pause.
	if s.bwPrevAt.IsZero() || now.Sub(s.bwPrevAt) > 4*time.Second {
		s.badSamples = 0
		s.bwPrev, s.bwPrevAt, s.bwKbpsNow = tot, now, 0
		return
	}
	el := now.Sub(s.bwPrevAt).Seconds()
	if el >= 0.2 {
		s.bwKbpsNow = int(float64(tot-s.bwPrev) * 8 / 1000 / el)
		s.bwPrev, s.bwPrevAt = tot, now
	}
}

func (s *session) adaptBitrate(st proto.StatsReport) {
	cur := int(s.h.bitrate.Load())
	cap := int(boundedRate(s.h.maxBitrate.Load(), s.relayLimit()))
	if cap <= 0 {
		cap = cur
	}
	s.sampleBandwidth()
	kbpsNow := s.bwKbpsNow
	next := cur
	switch {
	case st.LossMilliPercent > 1000:
		s.badSamples = 0 // an invalid ratio is neither pressure nor proof of recovery
	case st.LossMilliPercent >= 20:
		// 单次采样抖动很常见，连续两次判丢才降档，避免把 4K 一路压到糊
		s.badSamples++
		if s.badSamples >= 2 {
			next = cur * 88 / 100
			s.badSamples = 0
		}
	case st.LossMilliPercent >= 5:
		s.badSamples++
		if s.badSamples >= 2 {
			next = cur * 95 / 100
			s.badSamples = 0
		}
	default:
		s.badSamples = 0 // even a high-RTT clean sample interrupts the loss streak
		// Only a measured RTT and sustained demand justify increasing the rate.
		if st.RTTMs > 0 && st.RTTMs < 80 && kbpsNow*100 >= cur*60 {
			next = cur * 108 / 100
		}
	}
	// Preserve the original 6 Mbit/s floor for ordinary high-rate streams;
	// a smaller custom/relay ceiling must still be able to back off on loss.
	floor := max(int(proto.MinQualityKbps), min(6000, cap/2), cap/6)
	if next < floor && next < cur {
		next = min(cur, floor)
	}
	if next > cap {
		next = cap
	}
	if next != cur && s.requestedRate.CompareAndSwap(0, int32(next)) {
		return // the video worker reports the applied value
	}
	_ = s.send(proto.CtrlBitrate, proto.U32(uint32(s.h.bitrate.Load())))
}

func (s *session) applyRequestedBitrate(configure, restart func(videoProfile) bool) bool {
	if rate := s.requestedRate.Swap(0); rate != 0 {
		limit := s.relayLimit()
		p := s.activeProfile()
		p.kbps = boundedRate(min(rate, s.h.maxBitrate.Load()), limit)
		if !configure(p) {
			p = s.activeProfile()
		}
		if !s.commitProfile(p, limit, restart) {
			return false
		}
		_ = s.send(proto.CtrlBitrate, proto.U32(uint32(s.h.bitrate.Load())))
	}
	return true
}

// inject is called with inputMu held by the desktop or window input gate.
func (s *session) inject(e proto.InputEvent) {
	switch e.Type {
	case proto.InMouseBtn:
		s.sendButton(int(e.P1), e.P2 != 0)
		return
	case proto.InKey:
		if e.P1 < 0 || e.P1 > 0xff || e.P2 < 0 || e.P2 > 0xff || (e.P1 == 0 && e.P2 == 0) {
			return
		}
		k, down := heldKey{vk: int(e.P1), scan: int(e.P2), ext: e.P4 != 0}, e.P3 != 0
		if !down && k.scan == 0 {
			if releases := s.heldVariants(k); len(releases) > 0 {
				for _, pressed := range releases {
					s.sendKey(pressed, false)
				}
				return
			}
		}
		s.sendKey(k, down)
		return
	}
	input := s.inputAPI()
	before := input.rejectedCount()
	switch e.Type {
	case proto.InMouseAbs:
		input.absolute(int(e.P1), int(e.P2))
	case proto.InMouseRel:
		input.relative(int(e.P1), int(e.P2))
	case proto.InMouseWheel:
		input.wheel(int(e.P1))
	case proto.InTouch:
		if !winapi.Touch(int(e.P1), int(e.P2), int(e.P4), int(e.P3)) {
			log.Printf("Touch inject failed")
		} else {
			log.Printf("Touch injected: id=%d flags=%d at %d,%d", e.P3, e.P4, e.P1, e.P2)
		}
	}
	s.inputAccepted(before)
}

// Each physical edge is a separate native write. Commit it only on success:
// a rejected up must remain eligible for cleanup on blur or disconnect, and
// a rejected down must never manufacture a release on the local desktop.
func (s *session) sendKey(k heldKey, down bool) {
	input := s.inputAPI()
	before := input.rejectedCount()
	input.key(k.vk, k.scan, down, k.ext)
	if !s.inputAccepted(before) {
		return
	}
	s.heldMu.Lock()
	if down {
		s.heldKey[k.id()] = k
	} else {
		delete(s.heldKey, k.id())
	}
	s.heldMu.Unlock()
}

func (s *session) sendButton(button int, down bool) {
	input := s.inputAPI()
	before := input.rejectedCount()
	input.button(button, down)
	if !s.inputAccepted(before) {
		return
	}
	s.heldMu.Lock()
	if down {
		s.heldBtn[button] = true
	} else {
		delete(s.heldBtn, button)
	}
	s.heldMu.Unlock()
}

// releaseAll releases only still-held inputs tracked by this session. inputMu is held.
func (s *session) releaseAll() int {
	s.heldMu.Lock()
	keys := make([]heldKey, 0, len(s.heldKey))
	for _, k := range s.heldKey {
		keys = append(keys, k)
	}
	btns := make([]int, 0, len(s.heldBtn))
	for b := range s.heldBtn {
		btns = append(btns, b)
	}
	s.heldMu.Unlock()
	for _, k := range keys {
		s.sendKey(k, false)
	}
	for _, b := range btns {
		s.sendButton(b, false)
	}
	return len(keys) + len(btns)
}

var _ = strings.TrimSpace
