package main

import (
	"context"
	"log"
	"math"
	"os"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"opengv/internal/desktopui"
	"opengv/internal/frameclock"
	"opengv/internal/ident"
	"opengv/internal/keymap"
	"opengv/internal/media"
	"opengv/internal/mediapref"
	"opengv/internal/mygowindow"
	"opengv/internal/nativevideo"
	"opengv/internal/power"
	"opengv/internal/proto"
	"opengv/internal/winapi"
)

// runSessionWindow owns the UI lifetime for exactly one live peer.
func runSessionWindow(addr, password string, viewOnly bool) error {
	return runReportedSessionWindow(addr, password, viewOnly, false, "")
}

// runReportedSessionWindow opens one control window. tool names the tool that
// window opens once its control channel is ready; "" opens none.
func runReportedSessionWindow(addr, password string, viewOnly, report bool, tool string) error {
	// Only the LAN control child probes. Overlap window creation, but
	// start the wait budget only when the session worker is ready.
	var probe *sessionDecoderProbe
	if !viewOnly {
		probe = newSessionDecoderProbe(media.DesktopDecoderMask)
	}

	return runLiveWindow(context.Background(), addr, viewOnly, report && !viewOnly, false, tool, probe, nil, func(ctx context.Context, p *livePresenter, input *liveInputQueue) error {
		return probe.connect(ctx, func(mask byte) error {
			return runLiveSession(ctx, addr, password, viewOnly, p, input, mask)
		})
	})
}

func runLiveWindow(parent context.Context, label string, viewOnly, report, directoryPreview bool, tool string, probe *sessionDecoderProbe, wallpaper ui.ImageSource, run func(context.Context, *livePresenter, *liveInputQueue) error) error {
	if err := parent.Err(); err != nil {
		return err
	}
	releaseRole, err := acquireSessionRole(false)
	if err != nil {
		return err
	}
	defer releaseRole()
	var reporter sessionReporter
	if report { // Private account-child status (control or viewing), or LAN control.
		reporter.out = os.Stdout
		defer reporter.end()
	}
	uiLife, stopUI := context.WithCancel(parent)
	ctx, cancel := context.WithCancel(uiLife)
	if viewOnly {
		tool = "" // A watching session has no control channel, so no tool window.
	}
	var worker sync.WaitGroup
	if probe != nil {
		// A private native probe must not hold the session role on close.
		probe.start(ctx)
	}
	mygo.App.WhenReady(func() {
		s := &desktopui.Session{PeerName: label, Status: "正在连接…", ShowStats: mediapref.SessionStatsVisible(), ViewOnly: viewOnly, Wallpaper: wallpaper}
		s.OnStatsChanged = func(visible bool) {
			if err := mediapref.SaveSessionStatsVisible(visible); err != nil {
				log.Printf("网络状态显示偏好未能保存，仅本次会话生效：%v", err)
			}
		}
		keyboardStore, keyboardErr := mediapref.LocalKeyboardStore()
		if err := loadSessionKeyboardPreferences(s, keyboardStore, keyboardErr); err != nil {
			log.Printf("本机键盘设置读取失败，使用默认快捷键，按键提示已关闭：%v", err)
		}
		var input *liveInputQueue
		if !viewOnly {
			input = newLiveInputQueue(liveWheelDIPs())
			s.OnInput, s.OnInputReset = input.handle, input.reset
			// The mapping is local and survives restarts. A file that no longer
			// parses must not block a session, so it degrades to pass-through.
			if table, err := LoadKeymap(); err != nil {
				log.Printf("按键映射读取失败，本次全部按原样发送：%v", err)
			} else {
				input.setKeymap(table)
				s.KeymapRules = table.Lines()
			}
		}
		var p *livePresenter
		layout := bindVideoLayout(s)
		w := newSessionWindow("OpenGV · "+label, s)
		hwnd := w.NativeHandle()
		// The render thread may finish before Show has returned. Never publish
		// a hidden HWND to the parent, or block presentation on window creation.
		shown := make(chan struct{})
		markShown := sync.OnceFunc(func() { close(shown) })
		w.OnShow(markShown)
		if w.IsVisible() {
			markShown()
		}
		renderer := mygowindow.NewVideo(hwnd)
		layout.attach(renderer.SetLayout)
		w.OnResize(renderer.Redraw)
		presentClock := frameclock.New()
		logShared := sync.OnceFunc(func() { log.Print("OpenGV shared D3D11 video") })
		displayedIndex, width, height := -1, 0, 0
		selectDisplay := func(index int) {
			if p.requestDisplay(index) {
				s.ResetInput()
				s.DisplayBusy = true
			}
		}
		nextDisplay := func() {
			if n := len(s.Displays); n > 1 {
				selectDisplay((s.DisplayIndex + 1) % n)
			}
		}
		setQuality := func(kbps int32) {
			if p.requestQuality(kbps) {
				s.QualityBusy = true
			}
		}
		setQualitySettings := func(kbps, fps int32, color uint32) {
			if p.requestSettings(kbps, fps, color) {
				s.QualityBusy = true
			}
		}
		// All changes to controls are delivered through a separate, bounded
		// model mailbox. Neither a blocked UI nor a slow native wake holds
		// up decoding, drawing, or the next presentation.
		updates := newModelMailbox(uiLife, &worker, desktopui.Updater(w), func(m liveSessionModel, frameW, frameH int) {
			if w.IsDestroyed() {
				return
			}
			if m.ended || s.DisplayIndex != m.displayIndex || (s.FrameWidth != frameW || s.FrameHeight != frameH) && !m.stream.enabled {
				s.ResetInput()
			}
			s.FrameWidth, s.FrameHeight = frameW, frameH
			if frameW > 0 || m.ended {
				s.Wallpaper = nil
			}
			if m.ended {
				s.FrameWidth, s.FrameHeight = 0, 0
			}
			s.PeerName, s.DisplayName, s.Status = m.peerName, m.displayName, m.status
			s.Conn, s.Stats, s.Ended, s.AudioReady = m.conn, m.stats, m.ended, m.audioReady
			s.Displays, s.DisplayIndex = m.displays, m.displayIndex
			s.DisplayBusy, s.DisplayNotice = m.displayBusy, m.displayNotice
			s.StreamTier, s.StreamChanging, s.OnStreamSize = m.stream.manual, m.stream.pending != 0, nil
			s.StreamSourceWidth, s.StreamSourceHeight = m.stream.source(m.displayIndex)
			if m.stream.enabled && m.videoReady && !m.ended && !viewOnly {
				s.OnStreamSize = p.requestStreamSize
			}
			s.SetMouseScene(m.smartMouse, m.mouseDeadline())
			s.OnClipboardSync, s.ClipboardSyncOn, s.ClipboardLimit = nil, false, 0
			s.ClipboardOverLimit = false
			if m.clipboardLimit > 0 && !viewOnly && !m.limitedAssist && !m.ended {
				epoch := p.clipEpoch.Load()
				s.OnClipboardSync = p.setClipboardSync
				s.ClipboardSyncOn, s.ClipboardOverLimit = epoch.enabled(), epoch.warned()
				s.ClipboardLimit = m.clipboardLimit
			}
			if m.limitedAssist {
				// Unsupported controls would end the entire LAN session, including proxies.
				s.OnSetPrivacy, s.OnSendCtrlAltDel = nil, nil
				s.OnRestartDevice, s.OnShutdownDevice = nil, nil
				s.OnOpenTerminal, s.OnOpenPortMap, s.OnOpenFiles = nil, nil, nil
			}
			s.OnAppWindows = nil
			if m.appWindowsV1 && m.videoReady && !m.ended && !viewOnly && p.apps != nil {
				s.OnAppWindows = p.apps.showPicker
			}
			p.updateTerminal(m)
			if m.ended {
				if p.apps != nil && ctx.Err() == nil {
					p.apps.closeAfterDisconnect(w, p.apps.appFocused())
				} else {
					p.apps.close()
				}
			}
			s.PrivacyOn = m.privacy
			m.projectQuality(s, viewOnly)
			if s.QualityControl {
				s.OnQuality = setQuality
			} else {
				s.OnQuality = nil
			}
			if s.QualitySettings {
				s.OnQualitySettings = setQualitySettings
				s.OnAutomaticQuality = p.requestAutomaticQuality
			} else {
				s.OnQualitySettings = nil
				s.OnAutomaticQuality = nil
			}
			if m.displaySwitchV1 && m.videoReady && !m.ended && len(m.displays) > 1 {
				s.OnSelectDisplay, s.OnSwitchDisplay = selectDisplay, nextDisplay
			} else {
				s.OnSelectDisplay, s.OnSwitchDisplay = nil, nil
			}
		})
		p = &livePresenter{allowGPU: os.Getenv("OGV_DISABLE_SHARED_VIDEO") != "1",
			input:            input,
			qualityRequests:  make(chan proto.QualityChange, 1),
			settingsRequests: make(chan proto.QualitySettings, 1),
			model:            liveSessionModel{peerName: s.PeerName, status: s.Status},
			displayRequests:  make(chan int, 1),
			schedule:         w.Update,
			autoTool:         tool,
			scheduleVideo:    renderer.Schedule,
			postApp:          w.Update,
			apply: func(m liveSessionModel, next liveFrame) []byte {
				if m.ended {
					next.release()
					renderer.Clear()
					updates.publish(m, 0, 0)
					return next.pix
				}
				if next.hasImage() {
					p.applyVideo(next, m.displayIndex)
				}
				updates.publish(m, width, height)
				return nil
			},
			applyVideo: func(next liveFrame, index int) []byte {
				if width != next.w || height != next.h || displayedIndex != index {
					p.presentGaps.reset()
				}
				shared := next.handle != 0
				renderer.Submit(nativevideo.Frame{
					Width: next.w, Height: next.h, NV12: next.pix, Handle: next.handle, TextureID: next.textureID,
					Release: func() {
						if next.pix != nil {
							p.discardNV12(next.pix)
						}
					},
					OnDrawn: func() { p.drawn.Add(1) },
					OnFailure: func(err error) {
						if shared {
							if !p.fallbackGPU.Swap(true) {
								log.Printf("OpenGV GPU 纹理导入失败，切换到 NV12: %v", err)
							}
							return
						}
						log.Printf("OpenGV 原生画面呈现失败: %v", err)
						p.update(func(m *liveSessionModel) {
							m.ended, m.status = true, "无法呈现远程画面，请检查显卡驱动后重试"
						})
						cancel()
					},
					OnPresented: next.mark.hook(func() {
						// The renderer serializes flush and presentation. Keep
						// the backdrop (and input gate) until a real flip, even
						// when the submitted frame is replaced or needs recovery.
						if width != next.w || height != next.h || displayedIndex != index {
							width, height = next.w, next.h
							updates.presented(width, height)
						}
						p.presentGaps.record(presentClock.Now())
						if shared {
							logShared()
						}
						if p.presented.Add(1) == 1 {
							log.Print("OpenGV DXGI video presented")
							log.Printf("OpenGV first frame presented: %d × %d", next.w, next.h)
							if reporter.out != nil {
								var thumbnail []byte
								if directoryPreview && next.pix != nil {
									thumbnail = makeDetailPreview(next.pix, next.w, next.h)
								}
								worker.Go(func() {
									defer clear(thumbnail)
									select {
									case <-ctx.Done():
									case <-shown:
										if ctx.Err() == nil {
											reporter.readyFrame(hwnd, thumbnail)
										}
									}
								})
							}
						} else if displayedIndex != index {
							log.Printf("OpenGV display %d presented: %d × %d", index+1, next.w, next.h)
						}
						displayedIndex = index
					}, shared),
				})
				return nil
			},
		}
		if !viewOnly {
			p.apps = newAppWorkspace(w, s, input)
			w.OnRestore(p.apps.releaseDesktopPark)
			w.OnClose(func(*mygo.CloseEvent) { p.apps.releaseDesktopPark() })
		}
		// Blur still releases input, but only minimizing this desktop defers video.
		w.OnMinimize(func() { renderer.SetMinimized(true); p.setMinimized(true) })
		w.OnRestore(func() { p.setMinimized(false); renderer.SetMinimized(false) })
		s.OnAudioMute = p.audioMuted.Store
		// Interaction switches travel over the live transport; the panel shows the
		// peer's confirmation and stays disabled until a transport exists.
		s.OnSetPrivacy = func(on bool) {
			p.sendControl(proto.CtrlPrivacy, proto.U32(uint32(liveInputBit(on))))
		}
		s.OnSendCtrlAltDel = func() { p.sendControl(proto.CtrlSAS, proto.U32(0)) }
		if !viewOnly {
			// Power requests ride the same control channel, and the host drops
			// them from a watching session, so they live under this guard too.
			s.OnRestartDevice = func() { p.requestPower(power.Restart) }
			s.OnShutdownDevice = func() { p.requestPower(power.Shutdown) }
			// Tool windows need the application control channel; a watching
			// session never gets one, so the menu stays disabled there.
			s.OnOpenTerminal = p.openTerminal
			s.OnOpenPortMap = p.openPortMap
			s.OnOpenFiles = p.openFileTransfer
			// Key mapping is applied on this side, so it needs no host support and
			// no protocol: saving it is all it takes for the next session to match.
			s.OnKeymap = func(rules []string) error {
				table, err := keymap.Parse(rules)
				if err != nil {
					return err
				}
				if err := SaveKeymapRules(table.Lines()); err != nil {
					return err
				}
				p.setKeymap(table)
				return nil
			}
		}
		if input != nil {
			bindDesktopMouse(w, s)
		}
		stopParentClose := context.AfterFunc(parent, func() { w.Update(w.Close) })

		// In-window shortcuts run only while this window has the focus: the
		// session view dispatches Ctrl+Alt+F (fullscreen), Ctrl+Shift+M
		// (title bar) and Ctrl+Q (disconnect) itself. Nothing polls the
		// keyboard globally anymore, and remote Ctrl+C stays session input
		// data, never a local hotkey.
		s.OnFullscreen = func() { w.Update(w.ToggleFullScreen) }
		s.OnDisconnect = func() { w.Update(w.Close) }
		w.OnClosed(func() {
			stopParentClose()
			s.ResetInput()
			p.apps.close()
			p.close()
			stopUI()
			cancel()
			renderer.Close()
		})
		// NativeHandle belongs to the UI thread. Capturing it does not probe any monitors.
		if !viewOnly {
			hwnd := w.NativeHandle()
			p.clipOwner = hwnd
			p.readWindowHz = func() uint32 { return winapi.WindowRefreshHz(hwnd) }
			// Events invalidate a cached mode; they never query Win32 or
			// change the encoder directly during dragging or transitions.
			w.OnMove(p.invalidateQualityWindow)
			w.OnResize(p.invalidateQualityWindow)
			layout.watchViewport(p)
			w.OnRestore(layout.updateViewport)
			w.OnEnterFullScreen(p.invalidateQualityWindow)
			w.OnLeaveFullScreen(p.invalidateQualityWindow)
			w.OnClosed(mygo.Screen.OnDisplaysChanged(p.invalidateQualityWindow))
		}
		worker.Go(func() {
			p.prepareSessionQuality(viewOnly, mediapref.SessionStreamQuality)
			err := run(ctx, p, input)
			releaseRole()
			if err != nil && ctx.Err() == nil {
				reason := desktopEndBeforeRender(err)
				reporter.finish(reason)
				log.Printf("会话结束：%v", err)
				status := reason.notice()
				if status == "" {
					status = err.Error()
				}
				p.update(func(m *liveSessionModel) {
					m.status, m.ended = status, true
				})
			} else {
				reporter.end()
			}
		})
	})
	err = mygo.App.Run()
	stopUI()
	cancel()
	worker.Wait()
	return err
}

// openDemoSession opens the OpenGV session preview with local sample data.
func openDemoSession(frame ui.ImageSource, viewOnly bool) *mygo.Window {
	s := &desktopui.Session{
		PeerName:    "9950Station · 演示",
		DisplayName: "显示屏 1（Generic PnP Monitor）",
		Status:      "会话界面预览 · 未连接设备",
		Frame:       frame,
		ShowStats:   true,
		Preview:     true,
		ViewOnly:    viewOnly,
		Conn: desktopui.SessionConnection{
			DeviceID:   "00000000-0000-4000-8000-000000000001",
			Version:    ident.AppVersion,
			OS:         "Windows 11 (10.0.28000)",
			Encryption: "无",
			Transport:  "LAN P2P",
		},
		Stats: desktopui.SessionStats{
			Duration:      "00:04:13",
			FPS:           "60 fps",
			SubmitFPS:     "60 fps",
			CoalescedFPS:  "0 帧/秒",
			Bitrate:       "17.0 Mbps",
			RTT:           "0 ms",
			FrameInterval: "16.7 ms",
			Loss:          "0.0%",
			Resolution:    "2160P",
		},
	}
	s.Displays = []string{s.DisplayName, "显示屏 2（演示）"}
	s.OnSelectDisplay = func(index int) {
		s.DisplayIndex, s.DisplayName = index, s.Displays[index]
	}
	s.OnSwitchDisplay = func() { s.OnSelectDisplay((s.DisplayIndex + 1) % len(s.Displays)) }
	return newSessionWindow("OpenGV · 会话界面预览", s)
}

func newSessionWindow(title string, s *desktopui.Session) *mygo.Window {
	w := mygo.NewWindow(mygo.WindowOptions{
		Title: title,
		Width: sessionInitialWidth, Height: sessionInitialHeight, UseContentSize: true,
		MinWidth: sessionMinWidth, MinHeight: sessionMinHeight,
		TitleBarStyle: mygo.TitleBarHidden, HideWindowButtons: true,
		TitleBarHeight: desktopui.SessionTitleBarHeight,
		Hidden:         true,
		Transparent:    s.NativeVideo,
		Content:        ui.View(s.View),
	})
	// Bounds would flush MyGo's deferred Show. Measure while hidden, on the
	// next UI turn so the view and its callbacks are ready before a resize.
	w.Update(func() { showInitialSessionWindow(w, s) })
	s.Window = desktopui.WindowControls{
		Minimize:       w.Minimize,
		ToggleMaximize: w.ToggleMaximize,
		Close:          w.Close,
		IsMaximized:    w.IsMaximized,
	}
	s.OnFitWindow = func() { w.Update(func() { fitSessionWindow(w, s) }) }
	s.OnDisconnect = w.Close
	s.OnFullscreen, s.IsFullscreen = w.ToggleFullScreen, w.IsFullScreen
	s.SetAlwaysOnTop, s.IsAlwaysOnTop = w.SetAlwaysOnTop, w.IsAlwaysOnTop
	deactivate := func() {
		s.Deactivate()
		desktopui.Invalidate(w)
	}
	w.OnBlur(deactivate)
	w.OnMinimize(deactivate)
	w.OnEnterFullScreen(deactivate)
	w.OnLeaveFullScreen(deactivate)
	w.OnMaximize(func() { desktopui.Invalidate(w) })
	w.OnUnmaximize(func() { desktopui.Invalidate(w) })
	desktopui.Invalidate(w)
	return w
}

// Window construction may synchronously mount the view and deliver its first
// DPI and inset before a HWND exists. Keep the last layout on the UI thread
// and replay it when the native presenter attaches.
type videoLayout struct {
	top   int
	scale nativevideo.Scale
	dpi   float32
	set   func(int, nativevideo.Scale, float32)
	size  ui.Size
	view  *livePresenter
}

func bindVideoLayout(s *desktopui.Session) *videoLayout {
	l := &videoLayout{dpi: 1}
	s.NativeVideo = true
	s.OnVideoLayout = func(inset float32, fit ui.Fit, dpi float32) {
		l.top = int(math.Round(float64(inset * dpi)))
		l.scale, l.dpi = nativeScale(fit), dpi
		if l.set != nil {
			l.set(l.top, l.scale, l.dpi)
		}
	}
	s.OnVideoViewport = func(size ui.Size) {
		l.size = size
		l.updateViewport()
	}
	return l
}

func (l *videoLayout) watchViewport(p *livePresenter) {
	l.view = p
	l.updateViewport() // replay an initial layout mounted before the presenter
}

// Use the renderer's content DIPs and scale together. ContentSize is in
// window DIPs and would count page zoom twice; a DPI, inset or fullscreen
// change may also happen without a corresponding window resize.
func (l *videoLayout) updateViewport() {
	p := l.view
	if p == nil {
		return
	}
	w := int(math.Round(float64(l.size.Width * l.dpi)))
	h := int(math.Round(float64(l.size.Height*l.dpi))) - l.top
	if w <= 0 || h <= 0 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	s := &p.model.stream
	if !p.closed && !p.minimized && (s.windowW != w || s.windowH != h) {
		s.windowW, s.windowH, s.moved = w, h, time.Now()
	}
}

func (l *videoLayout) attach(set func(int, nativevideo.Scale, float32)) {
	l.set = set
	set(l.top, l.scale, l.dpi)
}

func nativeScale(fit ui.Fit) nativevideo.Scale {
	switch fit {
	case ui.Cover:
		return nativevideo.Cover
	case ui.FillBox:
		return nativevideo.Stretch
	case ui.NaturalSize:
		return nativevideo.Original
	default:
		return nativevideo.Contain
	}
}
