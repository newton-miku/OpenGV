package main

import (
	"context"
	"log"
	"os"
	"sync"

	"github.com/egoist/mygo"
	bridge "github.com/egoist/mygo/opengvbridge"
	"github.com/egoist/mygo/ui"

	"opengv/internal/desktopui"
	"opengv/internal/frameclock"
	"opengv/internal/ident"
	"opengv/internal/keymap"
	"opengv/internal/media"
	"opengv/internal/mediapref"
	"opengv/internal/power"
	"opengv/internal/proto"
	"opengv/internal/winapi"
)

// Keep one image source mounted. Only its UI-thread frame pointer changes;
// each resulting scene retains its original image and presentation callback.
type sessionSurface struct{ *bridge.Video }

type videoPoster interface {
	PostVideo(func() bool)
}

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

	return runLiveWindow(context.Background(), addr, viewOnly, report && !viewOnly, false, tool, probe, func(ctx context.Context, p *livePresenter, input *liveInputQueue) error {
		return probe.connect(ctx, func(mask byte) error {
			return runLiveSession(ctx, addr, password, viewOnly, p, input, mask)
		})
	})
}

func runLiveWindow(parent context.Context, label string, viewOnly, report, directoryPreview bool, tool string, probe *sessionDecoderProbe, run func(context.Context, *livePresenter, *liveInputQueue) error) error {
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
	ctx, cancel := context.WithCancel(parent)
	if viewOnly {
		tool = "" // A watching session has no control channel, so no tool window.
	}
	var worker sync.WaitGroup
	if probe != nil {
		// A private native probe must not hold the session role on close.
		probe.start(ctx)
	}
	mygo.App.WhenReady(func() {
		s := &desktopui.Session{PeerName: label, Status: "正在连接…", ShowStats: mediapref.SessionStatsVisible(), ViewOnly: viewOnly}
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
		var w *mygo.Window
		var displayed []byte // UI-thread NV12 planes borrowed by Bitmap until the next update.
		var surface *sessionSurface
		var mounted, drewVideo bool
		var p *livePresenter
		w = newSessionWindowWithView("OpenGV · "+label, s, func(c *ui.Context) {
			s.View(c)
			if !mounted && s.Frame != nil {
				mounted = true
				// Ordinary go builds keep Window.Update. The video overlay in
				// preview and CI builds can repaint without rebuilding the view.
				if post, ok := any(c.Services()).(videoPoster); ok {
					notify := videoNotifications(ctx, &worker, post.PostVideo)
					p.mu.Lock()
					p.scheduleVideo = notify
					if app, ok := any(c.Services()).(interface{ PostApp(func()) }); ok {
						p.postApp = app.PostApp
					}
					p.mu.Unlock()
				}
			}
			if reporter.out != nil && s.Frame != nil && !drewVideo {
				drewVideo = true
				// Run after the view's first video frame has gone through MyGo's
				// render callback, not at decode or bitmap assignment time.
				var thumbnail []byte
				if directoryPreview {
					thumbnail = makeDetailPreview(displayed, s.FrameWidth, s.FrameHeight)
				}
				w.Update(func() {
					hwnd := w.NativeHandle()
					if len(thumbnail) == 0 {
						reporter.ready(hwnd)
						return
					}
					// The parent drains its own pipe. Keep a large record off the render thread.
					worker.Go(func() { defer clear(thumbnail); reporter.readyFrame(hwnd, thumbnail) })
				})
			}
		})

		var pool bridge.Pool
		presentClock := frameclock.New()
		onPresented := func() { p.presentGaps.record(presentClock.Now()) }
		logShared := sync.OnceFunc(func() { log.Print("OpenGV shared D3D11 video") })
		onSharedPresented := func() {
			onPresented()
			logShared()
		}
		var displayedIndex int
		var presented bool
		selectDisplay := func(index int) {
			s.ResetInput()
			if p.requestDisplay(index) {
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
		p = &livePresenter{allowGPU: os.Getenv("OGV_DISABLE_SHARED_VIDEO") != "1",
			input:            input,
			qualityRequests:  make(chan proto.QualityChange, 1),
			settingsRequests: make(chan proto.QualitySettings, 1),
			model:            liveSessionModel{peerName: s.PeerName, status: s.Status},
			displayRequests:  make(chan int, 1),
			schedule:         w.Update,
			autoTool:         tool,
			apply: func(m liveSessionModel, next liveFrame) []byte {
				s.PeerName, s.DisplayName, s.Status = m.peerName, m.displayName, m.status
				s.Conn, s.Stats, s.Ended, s.AudioReady = m.conn, m.stats, m.ended, m.audioReady
				s.Displays, s.DisplayIndex = m.displays, m.displayIndex
				s.DisplayBusy, s.DisplayNotice = m.displayBusy, m.displayNotice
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
				if m.ended {
					p.apps.close()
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
				if m.ended {
					next.release()
					s.ResetInput()
					s.Frame, s.FrameWidth, s.FrameHeight = nil, 0, 0
					surface, displayed = nil, nil
					return next.pix
				}
				return p.applyVideo(next, m.displayIndex)
			},
			applyVideo: func(next liveFrame, index int) []byte {
				if next.pix == nil && next.handle == 0 {
					return nil
				}
				var source *bridge.Video
				if next.handle != 0 {
					pool.OnPresented = next.mark.hook(onSharedPresented, true)
					source = pool.New(next.w, next.h, next.handle, next.textureID, &p.drawn, &p.presented, func() { p.fallbackGPU.Store(true) })
				} else {
					pool.OnPresented = next.mark.hook(onPresented, false)
					source = pool.NV12(next.w, next.h, next.pix, &p.drawn, &p.presented)
				}
				if displayedIndex != index || s.FrameWidth != next.w || s.FrameHeight != next.h {
					p.presentGaps.reset()
				}
				if s.FrameWidth != next.w || s.FrameHeight != next.h {
					s.ResetInput()
				}
				if surface == nil {
					surface = &sessionSurface{}
				}
				surface.Video = source
				s.Frame, s.FrameWidth, s.FrameHeight = surface, next.w, next.h
				old := displayed
				displayed = next.pix
				if !presented {
					presented = true
					log.Printf("OpenGV first frame presented: %d × %d", next.w, next.h)
				} else if displayedIndex != index {
					log.Printf("OpenGV display %d presented: %d × %d", index+1, next.w, next.h)
				}
				displayedIndex = index
				return old
			},
		}
		if !viewOnly {
			p.apps = newAppWorkspace(w, s, input)
		}
		// Blur still releases input, but only minimizing this desktop defers video.
		w.OnMinimize(func() { p.setMinimized(true) })
		w.OnRestore(func() { p.setMinimized(false) })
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
			cancel()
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
	return newSessionWindowWithView(title, s, s.View)
}

func newSessionWindowWithView(title string, s *desktopui.Session, view func(*ui.Context)) *mygo.Window {
	w := mygo.NewWindow(mygo.WindowOptions{
		Title: title,
		Width: sessionInitialWidth, Height: sessionInitialHeight, UseContentSize: true,
		MinWidth: sessionMinWidth, MinHeight: sessionMinHeight,
		TitleBarStyle: mygo.TitleBarHidden, HideWindowButtons: true,
		TitleBarHeight: desktopui.SessionTitleBarHeight,
		Hidden:         true,
		Content:        ui.View(view),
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
		w.Invalidate()
	}
	w.OnBlur(deactivate)
	w.OnMinimize(deactivate)
	w.OnEnterFullScreen(deactivate)
	w.OnLeaveFullScreen(deactivate)
	w.OnMaximize(w.Invalidate)
	w.OnUnmaximize(w.Invalidate)
	w.Invalidate()
	return w
}
