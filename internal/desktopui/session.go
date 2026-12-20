package desktopui

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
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
	DecodeQueueP95                                                               string // Local queue admission to decoder input, not transport latency.
	Duration                                                                     string
	Network                                                                      NetworkSignal
	InputWaitP95, InputWriteP95                                                  string
	PresentGapP95, PresentGapMax                                                 string // DXGI acceptance gaps between distinct pictures.
	VideoWriteP95, CaptureWriteP95                                               string
	FPS                                                                          string // Decoder output rate.
	PresentFPS, CaptureFPS, EncodeFPS, ReceiveFPS, DrawFPS, DecodeMS, QueueDrops string
	SubmitFPS                                                                    string // Video frame submissions, not monitor refreshes.
	CoalescedFPS                                                                 string // Pending frames replaced before submission.
	Bitrate                                                                      string
	VideoBytes                                                                   uint64  // Received video datagrams, excluding IP/UDP, control and audio.
	VideoKbps                                                                    float64 // Same interval and units as Bitrate, before formatting.
	RTT                                                                          string
	RTTTrend                                                                     RTTTrend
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
	Frame                   ui.ImageSource                                // Static previews only.
	Wallpaper               ui.ImageSource                                // Loading decoration only. Never arms input.
	NativeVideo             bool                                          // The presenter draws behind the transparent window.
	OnVideoLayout           func(topDIP float32, fit ui.Fit, dpi float32) // dpi is pixels per content DIP.
	OnVideoViewport         func(ui.Size)                                 // content DIPs, after OnVideoLayout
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

	Displays                              []string
	DisplayIndex                          int
	DisplayBusy                           bool
	OnStreamSize                          func(uint32)
	StreamTier                            uint32
	StreamChanging                        bool
	StreamSourceWidth, StreamSourceHeight int
	DisplayNotice                         string
	OnSurfaceClick                        func()
	OnInput                               func(SessionInput) bool
	OnInputReset                          func()
	OnSwitchDisplay                       func()
	OnSelectDisplay                       func(int)
	QualityControl                        bool
	QualityAutomatic                      bool   // Runtime mode, never inferred from target or received bitrate.
	QualityAutoReason                     string // Runtime explanation, not a measurement.
	QualityKbps                           int32  // Confirmed UI selection, not measured bandwidth.
	QualityAppliedKbps                    int32  // Confirmed encoder target.
	QualityAppliedFPS                     int32  // Confirmed encoder target, including when following the host.
	QualityDesiredKbps                    int32  // Requested bitrate (automatic or manual); not an acknowledged target.
	QualityDesiredFPS                     int32  // Requested FPS, or zero to follow the host.
	RelayMaxKbps                          int32  // Server policy, only when positively identified on the active relay route.
	QualityBusy                           bool
	QualityNotice                         string
	OnQuality                             func(int32)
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
	LocalDisplayHz uint32 // stable mode of the local window; not observed FPS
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
	OnClipboardSync    func(bool)
	OnSetPrivacy       func(bool)
	OnSendCtrlAltDel   func()
	OnReconnect        func()
	ClipboardSyncOn    bool
	ClipboardLimit     int // accepted text bytes for this transport; zero if unknown
	ClipboardOverLimit bool
	PrivacyOn          bool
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
	open, menuOpen                  bool
	controlBarHidden, displayMenu   bool
	refocusAfterMenu                bool
	panelInputWait, panelInputWrite string // frozen at panel open, not live while disarmed
	peekTitle                       bool
	stopDwell, hudDrag              func()
	videoScale                      sessionScale
	mouse                           desktopMouse
	inputSurface                    ui.Element
	inputArmed                      bool
	appKeys                         appWindowKeys
	localShortcutKeys               map[shortcutKeyID]bool
	qualityOpen                     bool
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
	colSessBar    = style.RGB(0xD7, 0xDC, 0xE0)
	colSessCanvas = style.RGB(0x08, 0x09, 0x0B)
	colSessTitle  = style.RGB(0x18, 0x1C, 0x22)
	colSessTime   = style.RGB(0x49, 0x50, 0x58)
	colSessInk    = style.RGB(0xD5, 0xD9, 0xDF)
	colSessFaint  = style.RGB(0x5E, 0x66, 0x71)
	colSessHover  = style.RGBA(0x00, 0x00, 0x00, 0.07)
	colSessOn     = style.RGBA(0xFF, 0xFF, 0xFF, 0.72)
	colStatLayer  = style.RGBA(0x0B, 0x14, 0x22, 0.88)
	colMenuShade  = style.RGBA(0x00, 0x00, 0x00, 0.28)
)

// Deactivate is for window transitions, not opening a local menu. A stale
// highlight (in particular Disconnect) must not survive switching apps.
func (s *Session) Deactivate() {
	if s.open || s.menuOpen || s.displayMenu {
		s.refocusAfterMenu = true
	}
	s.ResetInput()
	s.cancelTitleDwell()
	s.peekTitle = false
	s.open, s.menuOpen, s.displayMenu = false, false, false
	s.panelInputWait, s.panelInputWrite = "", ""
}

func (s *Session) fullscreenAction() func() {
	if s.OnFullscreen == nil {
		return nil
	}
	return s.toggleFullscreen
}

func (s *Session) toggleFullscreen() {
	if s.OnFullscreen != nil {
		s.Deactivate()
		s.OnFullscreen()
	}
}

// ToggleControlBar hides or shows the session control bar, the title bar that
// carries the window buttons and the control center. Its configured shortcut
// stays active while the bar is hidden; fullscreen hides it regardless.
func (s *Session) ToggleControlBar() {
	s.Deactivate()
	s.controlBarHidden = !s.controlBarHidden
}

// ControlBarVisible reports whether the title bar reserves space above
// the video. A temporary reveal must never change the video projection.
func (s *Session) ControlBarVisible() bool {
	if s.controlBarHidden {
		return false
	}
	return s.IsFullscreen == nil || !s.IsFullscreen()
}

func (s *Session) hasFrame() bool {
	return s.NativeVideo && s.FrameWidth > 0 && s.FrameHeight > 0 || s.Frame != nil
}

// Keep the native presenter and pointer projection in the same content DIPs.
// Window size participates even when the title inset and fit stay unchanged.
func (s *Session) watchVideoLayout() {
	c := ui.Current()
	type layout struct {
		size                                  ui.Size
		fit                                   ui.Fit
		scale                                 float32
		fullscreen, hidden, native, connected bool
	}
	ui.Watch(func() layout {
		revision()
		return layout{c.Size().Get(), s.videoFit(), c.Scale().Get() * c.Zoom(),
			s.IsFullscreen != nil && s.IsFullscreen(), s.controlBarHidden, s.NativeVideo, s.hasFrame() && !s.Ended}
	}, func(v, _ layout) {
		if s.OnVideoLayout != nil {
			var top float32
			if !v.fullscreen && !v.hidden {
				top = SessionTitleBarHeight
			}
			s.OnVideoLayout(top, v.fit, v.scale)
			if s.OnVideoViewport != nil {
				s.OnVideoViewport(v.size)
			}
		}
	})
}

// View mounts the session once. Controller updates change the surrounding
// chrome without replacing the focused input surface or a pending gesture.
func (s *Session) View() {
	mount()
	c := ui.Current()
	c.Root().Style(style.Background(style.RGBA(0, 0, 0, 0)))
	s.watchVideoLayout()
	ui.Watch(c.WindowActive().Get, func(active, wasActive bool) {
		if wasActive && !active {
			s.Deactivate()
			Refresh()
		}
	})
	ui.Watch(func() bool {
		revision()
		return s.canChooseDisplay() && len(s.Displays) > displayTabCapacity(c.Size().Get().Width) && !s.modalOpen()
	}, func(canPick, _ bool) {
		if !canPick && s.displayMenu {
			s.displayMenu = false
			Refresh()
		}
	})

	// Keep shortcuts available even before the first picture click.
	var active [shortcut.ActionCount]sessionChord
	root := ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Align(style.Stretch),
		style.Background(func() style.Color {
			revision()
			if s.NativeVideo && s.hasFrame() && !s.Ended {
				return style.RGBA(0, 0, 0, 0)
			}
			return colSessCanvas
		})).TabStop(false).FocusRing(false).AutoFocus().
		ObserveInput(func(ev ui.InputEvent) {
			s.observeShortcutPress(active, ev)
			if ev.Kind == ui.InputPointerDown {
				s.cancelTitleDwell()
			}
		})
	root.Children(func() {
		ui.DynamicOn(s.controlShortcuts, func(chords [shortcut.ActionCount]sessionChord) {
			active = chords
			s.bindControlShortcuts(chords)
		})
		ui.Show(func() bool {
			revision()
			return s.ControlBarVisible()
		}, s.titleBar)
		s.stage()
	})
	ui.Watch(revision, func(_, _ uint64) {
		if s.refocusAfterMenu {
			s.refocusAfterMenu = false
			if !s.modalOpen() {
				// Don't let Enter reopen the last menu after switching apps.
				root.Focus()
			}
		}
	})
}

// Fullscreen and high desktop scaling can leave less usable space than
// the normal window minimum. Reserve the local buttons before screen tabs.
func sessionWindowButtonWidth(width float32) float32 {
	if width < 480 {
		return 32
	}
	return 46
}

func (s *Session) clipboardWarning() bool {
	return s.ClipboardOverLimit && s.ClipboardSyncOn && s.OnClipboardSync != nil &&
		s.ClipboardLimit > 0 && !s.ViewOnly && !s.Ended
}

func (s *Session) titleDisplays() {
	size := ui.Current().Size()
	type tabs struct {
		labels string
		index  int
		busy   bool
		width  float32
	}
	ui.Show(func() bool { revision(); return s.canChooseDisplay() }, func() {
		ui.DynamicOn(func() tabs {
			revision()
			return tabs{strings.Join(s.Displays, "\x00"), s.DisplayIndex, s.displaySwitchBusy(), size.Get().Width}
		}, func(t tabs) { s.displayTabs(t.width) })
	}, func() {
		ui.Show(func() bool { return size.Get().Width >= 400 }, func() {
			screen := func() string { revision(); return s.screenLabel() }
			ui.Row().Style(style.Width(224), style.MinWidth(0), style.Height(34), style.AlignSelf(style.End), style.Shrink(1), style.Padding(0, 10), style.Gap(7), style.Align(style.Center), style.Background(colWhite), style.Radius(10, 10, 0, 0)).Children(func() {
				chromeIcon(iconMonitor, 17, colSessTitle)
				ui.Text(screen).Style(style.MinWidth(0), style.Shrink(1), style.SingleLine(true), style.FontSize(12), style.TextColor(colSessTitle)).Tooltip(screen)
			})
		})
	})
}

// Keep the title buttons and their accessibility IDs alive across display
// requests and acknowledgements, including an in-flight connection info press.
func (s *Session) titleBar() {
	size := ui.Current().Size()
	var signal ui.Element
	gap := func() float32 {
		if size.Get().Width < 640 {
			return 4
		}
		return 8
	}
	pad := func() float32 {
		if size.Get().Width < 640 {
			return 8
		}
		return 14
	}
	full := s.IsFullscreen != nil && s.IsFullscreen()
	bar := ui.Row().Style(style.Width(style.Fill), style.Height(SessionTitleBarHeight), style.NoShrink(true), style.PaddingLeft(pad), style.Align(style.Center), style.Background(colSessBar))
	if full {
		// A recalled full-screen header is not a draggable window. Its
		// blank area still belongs to the local UI, never to the desktop.
		bar.OnClick(action(s.ResetInput))
	} else {
		bar.DragWindow()
	}
	bar.Children(func() {
		ui.Row().Style(style.Height(SessionTitleBarHeight), style.Shrink(1), style.MinWidth(0), style.Gap(gap), style.Align(style.Center)).Children(func() {
			peer := func() string { revision(); return s.peerLabel() }
			ui.Show(func() bool { return size.Get().Width >= 400 }, func() {
				brandMark(22)
				ui.Text(peer).Style(style.MaxWidth(132), style.MinWidth(0), style.Shrink(1), style.SingleLine(true), style.FontSize(12), style.TextColor(colSessTitle)).Tooltip(peer)
			})
			ui.DynamicOn(func() string { revision(); label, _ := s.protectionBadge(); return label }, func(string) {
				label, shield := s.protectionBadge()
				tip := func() string {
					if size.Get().Width < 400 {
						return peer() + " · " + label
					}
					return label
				}
				ui.Image(shield).Style(style.Width(16), style.Height(16), style.NoShrink(true)).Label(label).Tooltip(tip)
			})
			ui.Show(func() bool { revision(); return s.ViewOnly }, func() {
				ui.Row().Style(style.Height(20), style.NoShrink(true), style.Radius(4), style.Padding(0, 6, 0, 6), style.Gap(4), style.Align(style.Center), style.Background(colSessOn)).Children(func() {
					chromeIcon(iconWatch, 13, colSessTitle)
					ui.Show(func() bool { return size.Get().Width >= 320 }, func() {
						ui.Text("观看模式").Style(style.FontSize(10), style.TextColor(colSessTitle), style.NoWrap(true))
					}, func() {
						ui.Text("观看").Label("观看模式").Style(style.FontSize(10), style.TextColor(colSessTitle), style.NoWrap(true))
					})
				})
			})
			s.titleDisplays()
			ui.Show(func() bool { revision(); return s.OnAppWindows != nil && !s.ViewOnly && !s.Ended }, func() {
				ui.DynamicOn(func() bool {
					revision()
					width := size.Get().Width
					return width < 640 || s.clipboardWarning() && width < 720 && s.canChooseDisplay()
				}, func(compactApp bool) {
					appWidth := float32(88)
					if compactApp {
						appWidth = 28
					}
					s.titleButton("独立窗口", appWidth, 28, func() {
						if s.OnAppWindows != nil && !s.Ended && !s.ViewOnly {
							s.OnAppWindows()
						}
					}, func() {
						ui.Row().Style(style.Gap(5), style.Align(style.Center)).Children(func() {
							chromeIcon(appWindowIcon, 16, colSessTitle)
							if !compactApp {
								ui.Text("独立窗口").Style(style.SingleLine(true), style.FontSize(12), style.TextColor(colSessTitle))
							}
						})
					})
				})
			})
			signal = s.titleButton("连接信息", 24, 28, s.toggleSignal, func() {
				ui.Row().Style(style.Align(style.End), style.Gap(2)).Children(func() {
					ui.DynamicOn(func() NetworkSignal {
						revision()
						_, _, count := s.signalStatus()
						if count == 0 {
							return SignalUnknown
						}
						return s.Stats.Network
					}, func(NetworkSignal) { s.signalBars() })
				})
			})
			type timing struct {
				width   float32
				warning bool
			}
			ui.DynamicOn(func() timing { revision(); return timing{size.Get().Width, s.clipboardWarning()} }, func(t timing) {
				width, warn := t.width, t.warning
				compact := width < 640
				duration := func() {
					if !compact {
						ui.Text(func() string { revision(); return sessDash(s.Stats.Duration) }).Style(style.MinWidth(48), style.NoShrink(true), style.FontSize(12), style.TextColor(colSessTime), style.SingleLine(true))
					}
				}
				if warn {
					// Use the duration slot, not another button or a layer on the video.
					ui.Column().Style(style.NoShrink(true), style.Align(style.Center)).Children(func() {
						duration()
						label := "复制超限，未同步"
						switch {
						case width < 320:
							ui.Text("复制").Style(style.FontSize(10), style.TextColor(colQualityError), style.NoWrap(true)).PassThrough(true)
							label = "未同步"
						case width < 720:
							label = "复制未同步"
						}
						ui.Text(label).Style(style.FontSize(10), style.TextColor(colQualityError), style.NoWrap(true)).PassThrough(true)
					})
				} else {
					duration()
				}
			})
		})
		ui.Spacer()
		ui.Row().Style(style.Height(SessionTitleBarHeight), style.NoShrink(true), style.Align(style.Center)).Children(func() {
			s.controlCenterButton()
			ui.Box().Style(style.Width(8), style.NoShrink(true))
			s.windowButton(func() (string, *ui.SVG, func()) { return "最小化", iconMin, s.Window.Minimize }, false)
			s.windowButton(func() (string, *ui.SVG, func()) {
				if s.IsFullscreen != nil && s.IsFullscreen() {
					return "退出全屏", iconExitFull, s.fullscreenAction()
				}
				if s.Window.IsMaximized != nil && s.Window.IsMaximized() {
					return "还原", iconRestore, s.Window.ToggleMaximize
				}
				return "最大化", iconMax, s.Window.ToggleMaximize
			}, false)
			s.windowButton(func() (string, *ui.SVG, func()) { return "关闭", iconClose, s.Window.Close }, true)
		})
	})

	s.signalPanel(signal)
}

// titleButton disables commands whose implementation is not connected yet.
func (s *Session) titleButton(label string, width, height float32, run, content func()) ui.Element {
	btn := ui.ButtonBase().Style(style.Width(width), style.Height(height), style.NoShrink(true), style.Radius(5),
		style.Hover(style.Background(colSessHover))).Label(label).Tooltip(label)
	btn.Disabled(func() bool { revision(); return run == nil || s.modalOpen() })
	if run != nil {
		btn.OnClick(action(run))
	}
	btn.Children(content)
	return btn
}

// windowButton builds a min/max/close button sized for the 40 DIP title bar.
func (s *Session) windowButton(state func() (string, *ui.SVG, func()), closeButton bool) {
	size := ui.Current().Size()
	label := func() string { revision(); name, _, _ := state(); return name }
	icon := func() *ui.SVG { revision(); _, img, _ := state(); return img }
	btn := ui.ButtonBase().Style(style.Width(func() float32 { return sessionWindowButtonWidth(size.Get().Width) }), style.Height(SessionTitleBarHeight),
		style.NoShrink(true), style.TextColor(colSessTitle)).Label(label).Tooltip(label).
		Disabled(func() bool { revision(); _, _, run := state(); return run == nil })
	btn.OnClick(action(func() {
		if _, _, run := state(); run != nil {
			run()
		}
	}))
	if closeButton {
		btn.Style(style.Hover(style.Background(style.RGB(0xE8, 0x11, 0x23)), style.TextColor(colWhite)))
	} else {
		btn.Style(style.Hover(style.Background(colSessHover)))
	}
	btn.Children(func() {
		ui.Icon(icon).Style(style.Width(14), style.Height(14), style.NoShrink(true)).PassThrough(true)
	})
}

func (s *Session) stage() {
	canvas := ui.Box().Key("desktop-canvas").Style(style.Width(style.Fill), style.Height(style.Fill), style.MinHeight(0))
	if s.OnSurfaceClick != nil {
		canvas.OnClick(func() {
			if s.OnSurfaceClick != nil && !s.ViewOnly && !s.modalOpen() {
				s.OnSurfaceClick()
				Refresh()
			}
		})
	}
	canvas = s.inputCanvas(canvas, nil)
	canvas.Children(func() {
		s.videoLayer()
		s.overlayLayer()
		s.titleTrigger()
	})

	// A temporary title covers the top of the picture without changing its
	// projection. Keep its menu anchor mounted until the menu closes.
	ui.Show(func() bool {
		revision()
		return !s.ControlBarVisible() && !s.mouse.captured && !s.modalOpen() &&
			(s.peekTitle || s.menuOpen || s.displayMenu || s.open)
	}, func() {
		ui.Column().Key("recalled-title").Style(style.Position(style.Absolute), style.Top(0), style.Left(0), style.Right(0), style.Height(SessionTitleBarHeight)).
			OnHover(func(in bool) {
				if !in && s.peekTitle {
					s.peekTitle = false
					Refresh()
				}
			}).Children(s.titleBar)
	})
	s.optionsPanel()
	s.powerDialog()
	s.keymapDialog()
}

const titleDwell = 420 * time.Millisecond

// Windows owns the first few DIPs of the resize border. Leave a reachable
// strip below it, while keeping the trigger small for fullscreen games.
func (s *Session) titleEdge() float32 {
	if (s.IsFullscreen == nil || !s.IsFullscreen()) && (s.Window.IsMaximized == nil || !s.Window.IsMaximized()) {
		return 18
	}
	return 5
}

func (s *Session) cancelTitleDwell() {
	if s.stopDwell != nil {
		s.stopDwell()
		s.stopDwell = nil
	}
}

// A passive hover strip never takes the press from the canvas. Only an
// uninterrupted dwell in an active window may recall the controls.
func (s *Session) titleTrigger() {
	c := ui.Current()
	eligible := func() bool {
		revision()
		return !s.ControlBarVisible() && !s.mouse.captured && !s.modalOpen() && c.WindowActive().Get()
	}
	ui.Watch(eligible, func(enabled, _ bool) {
		if !enabled {
			s.cancelTitleDwell()
			if s.peekTitle {
				s.peekTitle = false
				Refresh()
			}
		}
	})
	ui.Show(eligible, func() {
		ui.OnCleanup(s.cancelTitleDwell)
		ui.Box().Key("title-edge").Style(style.Position(style.Absolute), style.Top(0),
			style.Left(func() float32 { return c.Size().Get().Width/2 - 90 }),
			style.Width(180), style.Height(func() float32 { revision(); return s.titleEdge() })).
			OnHover(func(in bool) {
				s.cancelTitleDwell()
				if !in || s.peekTitle || s.mouse.held() {
					return
				}
				s.stopDwell = c.After(titleDwell, func() {
					s.stopDwell = nil
					if eligible() && !s.mouse.held() {
						s.peekTitle = true
						Refresh()
					}
				})
			})
	})
}

// Only static previews have a MyGo image. In a connected native session
// there is no picture element or opaque layer above the presenter.
func (s *Session) videoLayer() {
	ui.Show(func() bool {
		revision()
		return s.hasFrame() && !s.Ended
	}, func() {
		ui.Show(func() bool { revision(); return !s.NativeVideo }, func() {
			ui.DynamicOn(func() ui.Fit { revision(); return s.videoFit() }, func(fit ui.Fit) {
				ui.Image(func() ui.ImageSource { revision(); return s.Frame }).Fit(fit).
					Style(style.Width(style.Fill), style.Height(style.Fill)).PassThrough(true)
			})
		})
	}, s.loadingCanvas)
}

func (s *Session) loadingCanvas() {
	// Keep an opaque base even when DWM has nothing behind this surface.
	// A white veil preserves just the shapes of the wallpaper, without blur.
	ui.Column().Key("session-backdrop").Style(style.Width(style.Fill), style.Height(style.Fill),
		style.Align(style.Center), style.Justify(style.Center), style.Gap(9),
		style.Background(style.RGB(0xf6, 0xf9, 0xfc))).PassThrough(true).Children(func() {
		ui.Show(func() bool { revision(); return s.Wallpaper != nil && !s.Ended }, func() {
			ui.Image(func() ui.ImageSource { revision(); return s.Wallpaper }).Fit(ui.Cover).
				Style(style.Position(style.Absolute), style.Top(0), style.Left(0),
					style.Width(style.Fill), style.Height(style.Fill)).PassThrough(true)
			ui.Box().Style(style.Position(style.Absolute), style.Top(0), style.Left(0),
				style.Width(style.Fill), style.Height(style.Fill),
				style.Background(style.RGBA(255, 255, 255, .85))).PassThrough(true)
		})
		chromeIcon(iconMonitor, 32, colBlueD)
		ui.Text(func() string { revision(); return s.statusLabel() }).Style(style.FontSize(14),
			style.TextColor(colSessTitle), style.MaxWidth(style.Percent(90)), style.TextAlign(style.Center))
		ui.Text(func() string {
			revision()
			if s.Ended {
				return "请关闭会话窗口后，从首页重试"
			}
			return "等待远端画面"
		}).Style(style.FontSize(11), style.TextColor(colSessFaint), style.NoWrap(true))
	})
}

func (s *Session) overlayLayer() {
	ui.DynamicOn(func() string {
		revision()
		if s.hasFrame() && !s.Ended {
			return s.DisplayNotice
		}
		return ""
	}, func(notice string) {
		if notice != "" {
			ui.Row().Style(style.Position(style.Absolute), style.Left(12), style.Top(12), style.Padding(6, 10), style.Radius(5), style.Background(colStatLayer)).PassThrough(true).Children(func() {
				ui.Text(notice).Style(style.FontSize(11), style.TextColor(colWhite), style.SingleLine(true)).PassThrough(true)
			})
		}
	})
	ui.Show(func() bool { revision(); return s.ShowStats && !s.mouse.captured }, s.statsLayer)
	ui.Dynamic(func() {
		revision()
		s.keyEchoLayer()
		s.desktopMouseHint()
	})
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

// During a drag MyGo freezes hover. The input handler can update just the
// HUD hit test without rerendering the desktop on every pointer movement.
func (s *Session) trackHUDPointer() {
	if s.hudDrag != nil {
		s.hudDrag()
	}
}

func (s *Session) statsLayer() {
	c := ui.Current()
	ui.OnCleanup(func() { s.hudDrag = nil })
	type placement struct {
		layout streamhud.Layout
		count  int
		avoid  bool
	}
	ui.DynamicOn(func() placement {
		revision()
		size := c.Size().Get()
		if s.ControlBarVisible() {
			size.Height -= SessionTitleBarHeight
		}
		sx, sy := s.videoScales(size.Width, size.Height)
		layout := streamhud.Placed(size.Width, size.Height, sx*float32(s.FrameWidth), sy*float32(s.FrameHeight))
		layout.Compact = layout.Compact && !s.Preview && !s.Ended
		return placement{layout, len(s.statsRows(layout.Compact)),
			s.hasFrame() && !s.Ended && !s.modalOpen() && !s.menuOpen && !s.open && !s.displayMenu}
	}, func(p placement) {
		s.hudDrag = nil
		if p.count == 0 {
			return
		}
		right, bottom := float32(streamhud.Inset), float32(streamhud.Inset)
		w, h := float32(sessionStatsWidth), float32(2*streamhud.Padding+streamhud.RowHeight*p.count)
		if p.layout.Band {
			cols, lines := streamhud.BandGrid(p.count)
			right, bottom = float32(streamhud.BandInset), 1
			w, h = float32(cols*streamhud.BandCell), float32(lines*streamhud.RowHeight)
		}
		over := ui.NewSignal(false)
		if p.avoid {
			zoneW, zoneH := w+right+4, h+bottom+4
			ui.Box().Key("stats-corner").Style(style.Position(style.Absolute), style.Bottom(0), style.Right(0),
				style.Width(zoneW), style.Height(zoneH)).OnHover(over.Set)
			s.hudDrag = func() {
				b := s.inputSurface.Bounds()
				x, y := s.mouse.x, s.mouse.y
				over.Set(x >= b.W-zoneW && x < b.W && y >= b.H-zoneH && y < b.H)
			}
		}
		ui.Show(func() bool { return !over.Get() || !c.WindowActive().Get() }, func() {
			var panel ui.Element
			if p.layout.Band {
				panel = ui.Row().Style(style.Wrap(true), style.Justify(style.Center))
			} else {
				panel = ui.Column().Style(style.Padding(streamhud.Padding, streamhud.PadX))
			}
			panel.Style(style.Position(style.Absolute), style.Right(right), style.Bottom(bottom),
				style.Width(w), style.Height(h), style.Radius(4), style.Background(style.RGBA(0, 0, 0, streamhud.BackgroundAlpha))).
				Label("会话统计").Cache().PassThrough(true).Children(func() {
				for i := range p.count {
					text := ui.Text(func() string {
						revision()
						if rows := s.statsRows(p.layout.Compact); i < len(rows) {
							return rows[i]
						}
						return ""
					}).Style(style.Height(streamhud.RowHeight), style.Font(streamhud.Font), style.FontSize(streamhud.FontSize),
						style.TextColor(colWhite), style.SingleLine(true)).TruncateMiddle().PassThrough(true)
					if p.layout.Band {
						text.Style(style.Width(streamhud.BandCell), style.TextAlign(style.Center))
					} else {
						text.Style(style.Width(style.Fill))
					}
				}
			})
		})
	})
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
	fields = append(fields, paths[0], paths[1])
	if !s.Ended && !s.Preview && !s.ViewOnly && s.QualityControl && !s.DisplayBusy && s.QualityAppliedKbps > 0 && s.QualityAppliedFPS > 0 {
		_, target, _, _ := s.qualityReadings()
		fields = append(fields, [2]string{"编码目标", target})
	}
	if !s.Ended && !s.Preview && !s.ViewOnly && s.QualityAutomatic && s.LocalDisplayHz != 0 {
		hz := fmt.Sprintf("本机 %d Hz", s.LocalDisplayHz)
		if s.HostDisplayHz != 0 {
			hz += fmt.Sprintf(" / 对端 %d Hz", s.HostDisplayHz)
		}
		fields = append(fields, [2]string{"屏幕刷新率", hz})
	}
	fields = append(fields, [2]string{"加密方式", conn.Encryption})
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
	if s.open {
		s.open = false
		return
	}
	s.openConnectionInfo()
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

func (s *Session) statFields() []string { return s.statsRows(false) }

func (s *Session) statsRows(compact bool) []string {
	stats := s.currentStats()
	fps := stats.PresentFPS
	if fps == "" {
		fps = stats.FPS
	}
	key := streamhud.Sample{Duration: stats.Duration, Transport: s.currentConnection().Transport,
		FPS: fps, Bitrate: stats.Bitrate, RTT: stats.RTT, Interval: stats.FrameInterval, Loss: stats.Loss,
		Resolution: stats.Resolution, Preview: s.Preview}
	if compact {
		key.Duration, key.Transport, key.Interval, key.Resolution = "", "", "", ""
	}
	if cached := &s.statsCache; cached.rows == nil || key != cached.key {
		*cached = sessionStatsCache{key: key, rows: key.Rows()}
	}
	return s.statsCache.rows
}

func (stats SessionStats) qualityFields() [][2]string {
	return [][2]string{
		{"解码帧间隔", stats.FrameInterval},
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

func sessSection(title string) {
	ui.Text(title).Style(style.FontSize(9), style.FontWeight(style.Bold), style.TextColor(colTxt3), style.NoWrap(true))
	ui.Box().Style(style.Width(style.Fill), style.Height(4), style.NoShrink(true))
}

func sessInfoRow(label, value string) {
	ui.Row().Style(style.Width(style.Fill), style.Height(22), style.NoShrink(true), style.Gap(8), style.Align(style.Center)).Children(func() {
		ui.Text(label).Style(style.Width(92), style.NoShrink(true), style.FontSize(10), style.TextColor(colTxt2), style.SingleLine(true))
		ui.Text(sessDash(value)).Style(style.Grow(1), style.MinWidth(0), style.TextAlign(style.End), style.FontSize(10), style.TextColor(colTxt), style.SingleLine(true)).TruncateMiddle().Tooltip(sessDash(value))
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
