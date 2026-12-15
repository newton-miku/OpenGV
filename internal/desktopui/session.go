package desktopui

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"opengv/internal/power"
	"opengv/internal/shortcut"
	"opengv/internal/streamhud"
)

// SessionTitleBarHeight is the height, in DIPs, of the session window's title bar.
const SessionTitleBarHeight = 40

const sessionStatsWidth = streamhud.Width
const sessionDemoMetrics = streamhud.PreviewLabel

// SessionTransportUnavailable labels a missing live route on an ongoing session.
const SessionTransportUnavailable = "链路暂不可用"

// SessionConnection describes the parameters negotiated for a remote session.
type SessionConnection struct {
	DeviceID     string
	Version      string
	OS           string
	Codec        string // Negotiated H.264 or the verbatim peer encoder report.
	DecoderPath  string // This receiver’s native decoder; never inferred from the renderer or peer.
	Encryption   string
	Transport    string
	IPVersion    string
	ICEPair      string // Local / remote candidate types, without endpoint addresses.
	ICEPolicy    string // Local session policy, independent of the selected path.
	PathEvidence string // Derived from the current selected pair, not from policy.
	Encrypted    bool   // Set only when the local transport confirms encryption.
}

// SessionStats is the live quality readout of a remote session.
type SessionStats struct {
	Duration                                                                     string
	FPS                                                                          string // Decoder output rate.
	PresentFPS, CaptureFPS, EncodeFPS, ReceiveFPS, DrawFPS, DecodeMS, QueueDrops string
	SubmitFPS                                                                    string // MyGo bitmap submissions, not monitor refreshes.
	CoalescedFPS                                                                 string // Pending frames replaced before submission.
	Bitrate                                                                      string
	RTT                                                                          string
	FrameInterval                                                                string
	Loss                                                                         string
	Resolution                                                                   string
}

// Session renders a remote-desktop session window: its own title bar, the
// remote canvas and the optional statistics layer.
type Session struct {
	Window                  WindowControls
	PeerName                string
	DisplayName             string
	Status                  string
	Ended                   bool
	Frame                   ui.ImageSource
	FrameWidth, FrameHeight int
	Conn                    SessionConnection
	Stats                   SessionStats
	ShowStats               bool
	statsCache              sessionStatsCache
	Preview                 bool // Static sample values, not measurements from a live session.
	ViewOnly                bool // Watching never enables the remote-input surface.
	OnStatsChanged          func(bool)
	OnFitWindow             func()
	OnAppWindows            func()

	Displays           []string
	DisplayIndex       int
	DisplayBusy        bool
	DisplayNotice      string
	OnSurfaceClick     func()
	OnInput            func(SessionInput) bool
	OnInputReset       func()
	OnSwitchDisplay    func()
	OnSelectDisplay    func(int)
	QualityControl     bool
	QualityAutomatic   bool   // Runtime mode, never inferred from target or received bitrate.
	QualityAutoReason  string // Runtime explanation, not a measurement.
	QualityKbps        int32  // Confirmed UI selection, not measured bandwidth.
	QualityAppliedKbps int32  // Confirmed encoder target.
	QualityAppliedFPS  int32  // Confirmed encoder target, including when following the host.
	QualityDesiredKbps int32  // Requested bitrate (automatic or manual); not an acknowledged target.
	QualityDesiredFPS  int32  // Requested FPS, or zero to follow the host.
	RelayMaxKbps       int32  // Server policy, only when positively identified on the active relay route.
	QualityBusy        bool
	QualityNotice      string
	OnQuality          func(int32)
	// V2 adds FPS and color; V1 still supports custom bitrate through OnQuality.
	QualitySettings    bool
	QualityFPS         int32
	QualityColor       uint32
	OnAutomaticQuality func(policy string) bool
	AdaptationPolicy   string // "FrameRate" | "Quality" | "Balanced" | ""
	OnQualitySettings  func(kbps, fps int32, color uint32)
	// Host picture capabilities, advertised during the handshake. Zero means
	// "not declared": the legacy 144 FPS ceiling and an unknown capture size.
	HostMaxFPS     int32
	HostDisplayHz  uint32
	HostWidth      int32
	HostHeight     int32
	OnFullscreen   func()
	IsFullscreen   func() bool
	OnDisconnect   func()
	IsAlwaysOnTop  func() bool
	SetAlwaysOnTop func(bool)
	AudioReady     bool
	AudioMuted     bool
	OnAudioMute    func(bool)
	OnCaptureMouse func(bool) bool // local foreground desktop only; acquisition can fail
	// Interaction and privacy switches negotiated with the peer. A nil
	// callback means this client has no channel for the option, so the panel
	// keeps it visible but disabled instead of pretending it works.
	OnClipboardSync  func(bool)
	OnSetPrivacy     func(bool)
	OnSendCtrlAltDel func()
	OnReconnect      func()
	ClipboardSyncOn  bool
	PrivacyOn        bool
	// KeyEcho shows the combination the local keyboard sends, over the bottom of
	// the video, for demos and screen recordings. It stays on this client and is
	// never negotiated with the peer.
	KeyEcho   bool
	OnKeyEcho func(bool)
	Shortcuts shortcut.Bindings // User-customizable session hotkeys.
	// OnOpenTerminal, OnOpenPortMap and OnOpenFiles open the被控端 tool windows.
	// They stay nil until the session has an application control channel, and the
	// menu then shows the entries disabled instead of pretending they work.
	OnOpenTerminal func()
	OnOpenPortMap  func()
	OnOpenFiles    func()
	// OnRestartDevice and OnShutdownDevice exist only inside a live session: the
	// request needs the authenticated control channel, so a device page tells the
	// user to start one instead of offering a button that cannot work.
	OnRestartDevice  func()
	OnShutdownDevice func()
	// OnKeymap replaces the key mapping this side applies before sending, and
	// reports a rejected table to the panel. KeymapRules mirrors what is live so
	// the panel opens with the current mapping, not an empty one.
	OnKeymap    func(rules []string) error
	KeymapRules []string

	// These are UI-thread state, retained across view rebuilds.
	open, menuOpen, dismissed     bool
	controlBarHidden, displayMenu bool
	peekTitle                     bool
	peekSince                     time.Time
	videoScale                    sessionScale
	mouse                         desktopMouse
	inputSurface                  ui.Handle
	inputArmed                    bool
	appKeys                       appWindowKeys
	localShortcutKeys             map[shortcutKeyID]bool
	qualityOpen                   bool
	// powerOpen gates the confirm dialog; powerAction is the pending request so
	// the dialog can name it after a rebuild.
	powerOpen   bool
	powerAction power.Action
	// keymapOpen gates the mapping panel; keymapDraft is the pending edit and
	// keymapError is what the last apply said, kept until the user changes it.
	keymapOpen         bool
	keymapDraft        []string
	keymapError        string
	qualityMbps        string
	qualityDraftFPS    int32
	qualityDraftColor  uint32
	qualityDraftEdited bool // only explicit picture edits may leave automatic mode
	echoText           string
	echoAt             time.Time
}

var (
	colSessBar    = ui.RGB(0xD7, 0xDC, 0xE0)
	colSessCanvas = ui.RGB(0x08, 0x09, 0x0B)
	colSessTitle  = ui.RGB(0x18, 0x1C, 0x22)
	colSessTime   = ui.RGB(0x49, 0x50, 0x58)
	colSessInk    = ui.RGB(0xD5, 0xD9, 0xDF)
	colSessFaint  = ui.RGB(0x5E, 0x66, 0x71)
	colSessHover  = ui.RGBA(0x00, 0x00, 0x00, 0.07)
	colSessOn     = ui.RGBA(0xFF, 0xFF, 0xFF, 0.72)
	colStatLayer  = ui.RGBA(0x0B, 0x14, 0x22, 0.88)
	colMenuShade  = ui.RGBA(0x00, 0x00, 0x00, 0.28)
)

// ToggleControlBar hides or shows the session control bar, the title bar that
// carries the window buttons and the control center. Its configured shortcut
// stays active while the bar is hidden; fullscreen hides it regardless.
func (s *Session) ToggleControlBar() {
	s.ResetInput()
	s.peekTitle, s.peekSince = false, time.Time{}
	s.controlBarHidden = !s.controlBarHidden
	s.open, s.menuOpen, s.displayMenu = false, false, false
}

// ControlBarVisible reports whether the title bar reserves space above
// the video. A temporary reveal must never change the video projection.
func (s *Session) ControlBarVisible() bool {
	if s.controlBarHidden {
		return false
	}
	return s.IsFullscreen == nil || !s.IsFullscreen()
}

// View renders the whole session window.
func (s *Session) View(c *ui.Context) {
	s.dismissed = false
	active := s.controlShortcuts(c)
	width, _ := c.Size()
	docked := s.ControlBarVisible()
	if !s.canChooseDisplay() || len(s.Displays) <= displayTabCapacity(width) || s.modalOpen() {
		s.displayMenu = false
	}

	// Keep the root in the focus chain even before the first picture click.
	// It observes shortcut edges without arming input or adding a Tab stop.
	ui.Column(c).Fill().AlignItems(ui.Stretch).Background(colSessCanvas).
		TabStop(false).FocusRing(false).AutoFocus().
		ObserveInput(func(ev ui.InputEvent) { s.observeShortcutPress(active, ev) }).Children(func() {
		if docked {
			s.titleBar(c)
		}
		s.stage(c, docked)
	})
}

func (s *Session) titleBar(c *ui.Context) {
	var signal ui.Element

	ui.Row(c).FillWidth().Height(SessionTitleBarHeight).Shrink(0).Padding(0, 0, 0, 14).
		AlignItems(ui.Center).Background(colSessBar).Cache().DragWindow().Children(func() {
		ui.Row(c).Height(SessionTitleBarHeight).Shrink(1).MinWidth(0).Gap(8).
			AlignItems(ui.Center).Children(func() {
			brandMark(c, 22)
			ui.Text(c, s.peerLabel()).MaxWidth(132).MinWidth(0).Shrink(1).
				SingleLine().FontSize(12).TextColor(colSessTitle).Tooltip(s.peerLabel())
			label, shield := s.protectionBadge()
			ui.Image(c, shield).Size(16, 16).Shrink(0).Label(label).Tooltip(label)
			if s.ViewOnly {
				ui.Row(c).Height(20).Shrink(0).Radius(4).PaddingX(6).Gap(4).AlignItems(ui.Center).Background(colSessOn).Children(func() {
					chromeIcon(c, iconWatch, 13, colSessTitle)
					ui.Text(c, "观看模式").FontSize(10).TextColor(colSessTitle).NoWrap()
				})
			}
			if s.canChooseDisplay() {
				s.displayTabs(c)
			} else {
				ui.Row(c).Width(224).MinWidth(0).Height(34).AlignSelf(ui.End).Shrink(1).
					PaddingX(10).Gap(7).AlignItems(ui.Center).Radius(10, 10, 0, 0).Background(colWhite).Children(func() {
					chromeIcon(c, iconMonitor, 17, colSessTitle)
					ui.Text(c, s.screenLabel()).MinWidth(0).Shrink(1).SingleLine().
						FontSize(12).TextColor(colSessTitle).Tooltip(s.screenLabel())
				})
			}
			if s.OnAppWindows != nil && !s.ViewOnly && !s.Ended {
				s.titleButton(c, "独立窗口", 88, 28, false, s.OnAppWindows, func() {
					ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
						chromeIcon(c, appWindowIcon, 16, colSessTitle)
						ui.Text(c, "独立窗口").SingleLine().FontSize(12).TextColor(colSessTitle)
					})
				})
			}
			signal = s.titleButton(c, "连接信息", 24, 28, s.open, s.toggleSignal, func() {
				ui.Row(c).AlignItems(ui.End).Gap(2).Children(func() {
					color := colSessFaint
					if !s.Ended && strings.TrimSpace(s.Conn.Transport) != "" && s.Conn.Transport != SessionTransportUnavailable {
						color = ui.RGB(0x00, 0x87, 0x68)
					}
					for _, height := range [...]float32{4, 7, 10} {
						ui.Box(c).Size(2, height).Radius(1).Background(color)
					}
				})
			})
			ui.Text(c, sessDash(s.Stats.Duration)).MinWidth(48).Shrink(0).FontSize(12).TextColor(colSessTime).SingleLine()
		})
		ui.Spacer(c)
		ui.Row(c).Height(SessionTitleBarHeight).Shrink(0).AlignItems(ui.Center).Children(func() {
			s.controlCenterButton(c)
			ui.Box(c).Width(8).Shrink(0)
			s.windowButton(c, "最小化", iconMin, s.Window.Minimize, false)
			label, icon := "最大化", iconMax
			if s.Window.IsMaximized != nil && s.Window.IsMaximized() {
				label, icon = "还原", iconRestore
			}
			s.windowButton(c, label, icon, s.Window.ToggleMaximize, false)
			s.windowButton(c, "关闭", iconClose, s.Window.Close, true)
		})
	})

	s.signalPanel(c, signal)
}

// titleButton disables commands whose implementation is not connected yet.
func (s *Session) titleButton(c *ui.Context, label string, width, height float32, active bool, action, content func()) ui.Element {
	btn := ui.ButtonBase(c).Size(width, height).Shrink(0).Radius(5).Label(label).Tooltip(label)
	if action == nil || s.modalOpen() {
		btn = btn.Disabled(true)
	} else {
		btn = btn.OnClick(action)
	}
	switch {
	case active:
		btn = btn.Background(colSessOn)
	case action != nil && btn.Hovered():
		btn = btn.Background(colSessHover)
	}
	btn.Children(content)
	return btn
}

// windowButton builds a min/max/close button sized for the 40 DIP title bar.
func (s *Session) windowButton(c *ui.Context, label string, icon *ui.SVG, action func(), closeButton bool) {
	btn := ui.ButtonBase(c).Size(46, SessionTitleBarHeight).Shrink(0).
		Label(label).Tooltip(label).Disabled(action == nil)
	color := colSessTitle
	if action != nil {
		btn = btn.OnClick(action)
		if btn.Hovered() {
			if closeButton {
				btn = btn.Background(ui.RGB(0xE8, 0x11, 0x23))
				color = colWhite
			} else {
				btn = btn.Background(colSessHover)
			}
		}
	}
	btn.Children(func() { chromeIcon(c, icon, 14, color) })
}

func (s *Session) stage(c *ui.Context, docked bool) {
	canvas := ui.Box(c.Key("desktop-canvas")).Fill().MinHeight(0).Background(colSessCanvas)
	if s.OnSurfaceClick != nil && !s.ViewOnly {
		canvas = canvas.OnClick(s.OnSurfaceClick)
	}
	canvas = s.inputCanvas(c, canvas, nil)
	canvas.Children(func() {
		s.videoLayer(c)
		s.overlayLayer(c)
	})

	// A sibling, not a child of the input surface. Reuse the exact same
	// title bar, including display tabs, window controls and menu anchors.
	if s.revealTitle(c, canvas, docked) {
		ui.Column(c.Key("recalled-title")).Absolute().Top(0).Left(0).Right(0).
			Height(SessionTitleBarHeight).Children(func() { s.titleBar(c) })
	}
}

const titleDwell = 420 * time.Millisecond

// The hidden title has no hit target. A brief pass over the top, a remote
// drag or a captured game mouse must never open controls or eat a click.
func (s *Session) revealTitle(c *ui.Context, canvas ui.Element, docked bool) bool {
	if docked || s.mouse.captured || s.modalOpen() {
		s.peekTitle, s.peekSince = false, time.Time{}
		return false
	}
	x, y, over := canvas.PointerPosition()
	width, _ := c.Size()
	_, held := canvas.PressedButton()
	inside := over && c.WindowActive() && !held && y >= 0
	// On a resizable frameless window the OS owns the first few DIPs
	// for resizing. Leave a reachable strip below that non-client edge.
	// Fullscreen has no resize border: keep its trigger small for games.
	edge := float32(5)
	if (s.IsFullscreen == nil || !s.IsFullscreen()) && (s.Window.IsMaximized == nil || !s.Window.IsMaximized()) {
		edge = 18
	}
	switch {
	case s.menuOpen || s.displayMenu || s.open:
		s.peekTitle = true // keep the anchor until the popover closes
	case s.peekTitle && inside && y < SessionTitleBarHeight:
		return true
	case inside && y < edge && x >= width/2-90 && x <= width/2+90:
		if s.peekSince.IsZero() {
			s.peekSince = c.Now()
		}
		if left := titleDwell - c.Now().Sub(s.peekSince); left > 0 {
			c.After(left)
			return false
		}
		s.peekTitle = true
	default:
		s.peekTitle = false
	}
	s.peekSince = time.Time{}
	return s.peekTitle
}

// The video image is never cached as part of the control layers.
func (s *Session) videoLayer(c *ui.Context) {
	if s.Frame != nil {
		ui.Image(c, s.Frame).Fill().Fit(s.videoFit()).PassThrough()
	} else {
		ui.Column(c).Fill().AlignItems(ui.Center).Justify(ui.Center).Gap(8).Children(func() {
			chromeIcon(c, iconMonitor, 32, colSessFaint)
			ui.Text(c, s.statusLabel()).FontSize(11).TextColor(colSessInk).NoWrap()
			hint := "等待远端画面"
			if s.Ended {
				hint = "请关闭会话窗口后，从首页重试"
			}
			ui.Text(c, hint).FontSize(9).TextColor(colSessFaint).NoWrap()
		})
	}
}

func (s *Session) overlayLayer(c *ui.Context) {
	if s.Frame != nil && s.DisplayNotice != "" {
		ui.Row(c).Absolute().Left(12).Top(12).Padding(6, 10).Radius(5).
			Background(colStatLayer).PassThrough().Children(func() {
			ui.Text(c, s.DisplayNotice).FontSize(11).TextColor(colWhite).SingleLine().PassThrough()
		})
	}
	if s.ShowStats && !s.mouse.captured {
		s.statsLayer(c)
	}
	s.keyEchoLayer(c)
	s.desktopMouseHint(c)
	s.optionsPanel(c)
	s.powerDialog(c)
	s.keymapDialog(c)
}

func (s *Session) setStatsVisible(show bool) {
	if show == s.ShowStats {
		return
	}
	s.ShowStats = show
	if s.OnStatsChanged != nil {
		s.OnStatsChanged(show)
	}
}

// statsLayer is the translucent readout in the bottom-right corner. The layer
// and every child pass clicks through to the canvas underneath.
func (s *Session) statsLayer(c *ui.Context) {
	rows := s.statFields()
	if len(rows) == 0 {
		return
	}
	ui.Column(c).Absolute().Right(10).Bottom(10).Size(sessionStatsWidth, float32(2*streamhud.Padding+streamhud.RowHeight*len(rows))).
		Padding(streamhud.Padding, 6).Radius(4).Background(ui.RGBA(0, 0, 0, streamhud.BackgroundAlpha)).
		Label("会话统计").Cache().PassThrough().Children(func() {
		for _, value := range rows {
			ui.Text(c, value).FillWidth().Height(streamhud.RowHeight).Font(streamhud.Font).FontSize(streamhud.FontSize).TextColor(colWhite).
				SingleLine().TruncateMiddle().PassThrough()
		}
	})
}

func (s *Session) signalPanel(c *ui.Context, anchor ui.Element) {
	panel := ui.PopoverBase(c, anchor, &s.open, func(p ui.Element) {
		p.Width(300).Height(380).Radius(10).Background(colWhite).Border(1, colLine).
			Shadow(0, 12, 30, -10, colMenuShade).Children(func() {
			ui.Column(c).Fill().Padding(14).AlignItems(ui.Stretch).Children(func() {
				ui.Text(c, "连接信息").FontSize(11).Bold().TextColor(colTxt).NoWrap()
				caption, section := "本次会话的协商参数与实时统计", "实时统计"
				if s.Preview {
					caption, section = sessionDemoMetrics, "演示统计"
				} else if s.Ended {
					section = "统计已停止"
				}
				ui.Text(c, caption).FontSize(9).TextColor(colTxt3).NoWrap()
				ui.Box(c).FillWidth().Height(8).Shrink(0)
				ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
					sessSection(c, "连接")
					for _, f := range s.connectionFields() {
						sessInfoRow(c, f[0], f[1])
					}
					ui.Box(c).FillWidth().Height(8).Shrink(0)
					sessSection(c, section)
					ui.Text(c, "画面提交指位图更新，不代表屏幕刷新率。").FontSize(9).TextColor(colTxt3).NoWrap()
					stats := s.currentStats()
					sessInfoRow(c, "采集 / 编码", sessDash(stats.CaptureFPS)+" / "+sessDash(stats.EncodeFPS))
					sessInfoRow(c, "接收帧率", stats.ReceiveFPS)
					sessInfoRow(c, "解码帧率", stats.FPS)
					sessInfoRow(c, "解码耗时", stats.DecodeMS)
					sessInfoRow(c, "绘制帧率", stats.DrawFPS)
					sessInfoRow(c, "DXGI 呈现帧率", sessDash(stats.PresentFPS))
					sessInfoRow(c, "队列丢弃", stats.QueueDrops)
					sessInfoRow(c, "画面提交帧率", stats.SubmitFPS)
					sessInfoRow(c, "待提交帧替换", stats.CoalescedFPS)
					for _, f := range stats.qualityFields() {
						sessInfoRow(c, f[0], f[1])
					}
				})
			})
		})
	})
	if panel.Valid() && panel.Dismissed() {
		s.dismissed = true
	}
}

// Keep the negotiated device and policy visible in the retained error window,
// but never present its last route as a currently selected path.
func (s *Session) currentConnection() SessionConnection {
	conn := s.Conn
	if s.Ended {
		if conn.Transport != "" {
			conn.Transport = "链路已断开"
		}
		conn.IPVersion, conn.ICEPair, conn.PathEvidence = "", "", ""
	}
	return conn
}

// Only these sender reports identify the backend that produced the stream.
// A negotiated codec / generic Media Foundation announcement proves no backend.
func (s *Session) mediaPathFields() [2][2]string {
	encoder, decoder := "未上报", "未检测"
	switch {
	case s.Ended:
		encoder, decoder = "已停止", "已停止"
	case s.Preview:
		encoder, decoder = "未测量", "未测量"
	default:
		switch report := s.Conn.Codec; report {
		case "H.264 · NVENC", "H.265 · NVENC", "AV1 · NVENC", "H.264 · MF 硬件", "H.264 · MF 软件":
			encoder = report
		case "":
		default:
			encoder = "路径未确认"
		}
		switch s.Conn.DecoderPath {
		case "pending":
			decoder = "检测中"
		case "d3d11":
			decoder = "GPU: D3D11 硬解"
		case "system-memory":
			decoder = "系统内存" // Output memory proves neither CPU decoding nor GPU decoding.
		}
	}
	return [2][2]string{{"被控端编码", encoder}, {"本机解码", decoder}}
}

func (s *Session) connectionFields() [][2]string {
	conn := s.currentConnection()
	paths := s.mediaPathFields()
	fields := [][2]string{
		{"设备 ID", conn.DeviceID},
		{"版本", conn.Version},
		{"系统", conn.OS},
	}
	if !s.Ended && !s.Preview && conn.Codec != "" && conn.Codec != paths[0][1] {
		fields = append(fields, [2]string{"视频信息", conn.Codec}) // Keep older reports verbatim.
	}
	fields = append(fields, paths[0], paths[1], [2]string{"加密方式", conn.Encryption})
	if conn.ICEPolicy != "" {
		fields = append(fields, [2]string{"连接策略", conn.ICEPolicy})
	}
	fields = append(fields, [2]string{"传输方式", conn.Transport})
	if conn.IPVersion != "" {
		fields = append(fields, [2]string{"IP 版本", conn.IPVersion})
	}
	if conn.ICEPair != "" {
		fields = append(fields, [2]string{"ICE 候选", conn.ICEPair})
	}
	if conn.PathEvidence != "" {
		fields = append(fields, [2]string{"路径证据", conn.PathEvidence})
	}
	return fields
}

func (s *Session) toggleSignal() {
	if s.dismissed {
		s.dismissed = false
		return
	}
	s.open = !s.open
	if s.open {
		s.menuOpen, s.displayMenu = false, false
	}
}

// Do not pass the last sampled rates off as current in a retained error window.
func (s *Session) currentStats() SessionStats {
	if s.Ended {
		return SessionStats{Duration: s.Stats.Duration}
	}
	return s.Stats
}

// Keep the overlay independent of the detailed connection panel. Changes
// to codec diagnostics or decode timings do not invalidate this snapshot.
type sessionStatsCache struct {
	key  streamhud.Sample
	rows []string
}

func (s *Session) statFields() []string {
	stats := s.currentStats()
	fps := stats.PresentFPS
	if fps == "" {
		fps = stats.FPS
	}
	key := streamhud.Sample{Duration: stats.Duration, Transport: s.currentConnection().Transport,
		FPS: fps, Bitrate: stats.Bitrate, RTT: stats.RTT, Interval: stats.FrameInterval, Loss: stats.Loss,
		Resolution: stats.Resolution, Preview: s.Preview}
	if cached := &s.statsCache; cached.rows == nil || key != cached.key {
		*cached = sessionStatsCache{key: key, rows: key.Rows()}
	}
	return s.statsCache.rows
}

func (stats SessionStats) qualityFields() [][2]string {
	return [][2]string{
		{"码率", stats.Bitrate},
		{"往返延迟", stats.RTT},
		{"帧间隔", stats.FrameInterval},
		{"组帧丢失率", stats.Loss},
		{"分辨率", stats.Resolution},
	}
}

func (s *Session) peerLabel() string {
	if v := strings.TrimSpace(s.PeerName); v != "" {
		return v
	}
	return "远端设备"
}

func (s *Session) screenLabel() string {
	if v := strings.TrimSpace(s.DisplayName); v != "" {
		return v
	}
	return "主屏"
}

func (s *Session) statusLabel() string {
	if v := strings.TrimSpace(s.Status); v != "" {
		return v
	}
	return "正在连接远端画面"
}

func sessSection(c *ui.Context, title string) {
	ui.Text(c, title).FontSize(9).Bold().TextColor(colTxt3).NoWrap()
	ui.Box(c).FillWidth().Height(4).Shrink(0)
}

func sessInfoRow(c *ui.Context, label, value string) {
	ui.Row(c).FillWidth().Height(22).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, label).Width(70).Shrink(0).FontSize(10).TextColor(colTxt2).SingleLine()
		ui.Text(c, sessDash(value)).Grow(1).MinWidth(0).TextAlign(ui.End).FontSize(10).TextColor(colTxt).
			SingleLine().TruncateMiddle().Tooltip(sessDash(value))
	})
}

// The displayed method is metadata, not proof that the connection is protected.
func (s *Session) protectionBadge() (string, *ui.SVG) {
	switch strings.ToLower(strings.TrimSpace(s.Conn.Encryption)) {
	case "无", "未加密", "none", "plaintext":
		return "未加密", sessPlainShield
	}
	if s.Conn.Encrypted {
		return "已加密", sessSecureShield
	}
	return "加密状态未确认", sessUnknownShield
}

var (
	sessPlainShield   = sessGlyph("#9a5714", `<path d="M12 2 4 6v5c0 5 3 8 8 11 5-3 8-6 8-11V6zM12 8v5m0 3v.1"/>`)
	sessSecureShield  = sessGlyph("#007c5e", `<path d="M12 2 4 6v5c0 5 3 8 8 11 5-3 8-6 8-11V6zm-4 10 3 3 5-6"/>`)
	sessUnknownShield = sessGlyph("#626a75", `<path d="M12 2 4 6v5c0 5 3 8 8 11 5-3 8-6 8-11V6zM9 12h6"/>`)
)

func sessGlyph(color, geometry string) *ui.SVG {
	icon, err := ui.ParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24"><g fill="none" stroke="` + color + `" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round">` + geometry + `</g></svg>`))
	if err != nil {
		panic(err) // Only built-in SVG constants are passed to sessGlyph.
	}
	return icon
}

func sessDash(v string) string {
	if strings.TrimSpace(v) == "" {
		return "—"
	}
	return v
}
