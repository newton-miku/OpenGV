package main

import (
	"context"
	"image"
	"log"
	"os"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"opengv/internal/desktopui"
	"opengv/internal/keymap"
	"opengv/internal/mediapref"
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
	return runLiveWindow(context.Background(), addr, viewOnly, report && !viewOnly, false, tool, func(ctx context.Context, p *livePresenter, input *liveInputQueue) error {
		return runLiveSession(ctx, addr, password, viewOnly, p, input)
	})
}

func runLiveWindow(parent context.Context, label string, viewOnly, report, directoryPreview bool, tool string, run func(context.Context, *livePresenter, *liveInputQueue) error) error {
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
	mygo.App.WhenReady(func() {
		s := &desktopui.Session{PeerName: label, Status: "正在连接…", ShowStats: true, ViewOnly: viewOnly}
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
		var drewVideo bool
		w = newSessionWindowWithView("OpenGV · "+label, s, func(c *ui.Context) {
			s.View(c)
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
		bitmap := ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 1, 1)))
		var displayedIndex int
		var p *livePresenter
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
		p = &livePresenter{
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
				if m.limitedAssist {
					// Unsupported controls would end the entire LAN session, including proxies.
					s.OnClipboardSync, s.OnSetMouseMode, s.OnSetPrivacy, s.OnSendCtrlAltDel = nil, nil, nil, nil
					s.ClipboardSyncOn, s.MouseModeRelative = false, false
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
				} else {
					s.OnQualitySettings = nil
				}
				if m.displaySwitchV1 && m.videoReady && !m.ended && len(m.displays) > 1 {
					s.OnSelectDisplay, s.OnSwitchDisplay = selectDisplay, nextDisplay
				} else {
					s.OnSelectDisplay, s.OnSwitchDisplay = nil, nil
				}
				if m.ended {
					s.ResetInput()
					s.Frame, s.FrameWidth, s.FrameHeight = nil, 0, 0
					return next.pix
				}
				if next.pix == nil {
					return nil
				}
				ySize := next.w * next.h
				matrix := ui.BT709
				if next.w < 1280 && next.h <= 576 {
					matrix = ui.BT601
				}
				bitmap.UpdateYUV(&ui.YUVImage{
					Format: ui.NV12, Width: next.w, Height: next.h, Matrix: matrix,
					Planes:  [3][]byte{next.pix[:ySize:ySize], next.pix[ySize:]},
					Strides: [3]int{next.w, next.w},
				})
				if s.FrameWidth != next.w || s.FrameHeight != next.h {
					s.ResetInput()
				}
				s.Frame, s.FrameWidth, s.FrameHeight = bitmap, next.w, next.h
				old := displayed
				displayed = next.pix
				if old == nil {
					log.Printf("OpenGV first frame presented: %d × %d", next.w, next.h)
				} else if displayedIndex != m.displayIndex {
					log.Printf("OpenGV display %d presented: %d × %d", m.displayIndex+1, next.w, next.h)
				}
				displayedIndex = m.displayIndex
				return old
			},
		}
		if !viewOnly {
			p.apps = newAppWorkspace(w, s, input)
		}
		s.OnAudioMute = p.audioMuted.Store
		// Interaction switches travel over the live transport; the panel shows the
		// peer's confirmation and stays disabled until a transport exists.
		s.OnSetMouseMode = func(rel bool) {
			p.sendControl(proto.CtrlSetMouseMode, proto.U32(uint32(liveInputBit(rel))))
		}
		s.OnClipboardSync = func(on bool) { p.clipOff.Store(!on) }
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
		s.OnRecenterCursor = func() { winapi.CenterCursor(w.NativeHandle()) }
		if input != nil {
			w.OnBlur(s.ResetInput)
		}
		stopParentClose := context.AfterFunc(parent, func() { w.Update(w.Close) })

		// In-window shortcuts run only while this window has the focus: the
		// session view dispatches Ctrl+Alt+F (fullscreen), Ctrl+Shift+M
		// (control bar) and Ctrl+Q (disconnect) itself. Nothing polls the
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
			p.readWindowHz = func() uint32 { return winapi.WindowRefreshHz(hwnd) }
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
		PeerName:       "9950Station · 演示",
		DisplayName:    "显示屏 1（Generic PnP Monitor）",
		Status:         "会话界面预览 · 未连接设备",
		Frame:          frame,
		ShowStats:      true,
		Preview:        true,
		ShowMicrophone: true,
		ViewOnly:       viewOnly,
		Conn: desktopui.SessionConnection{
			DeviceID:   "00000000-0000-4000-8000-000000000001",
			Version:    "1.0.0",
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
		Width: 1280, Height: 720, UseContentSize: true,
		MinWidth: 800, MinHeight: 480,
		TitleBarStyle: mygo.TitleBarHidden, HideWindowButtons: true,
		TitleBarHeight: desktopui.SessionTitleBarHeight,
		Content:        ui.View(view),
	})
	s.Window = desktopui.WindowControls{
		Minimize:       w.Minimize,
		ToggleMaximize: w.ToggleMaximize,
		Close:          w.Close,
		IsMaximized:    w.IsMaximized,
	}
	s.OnDisconnect = w.Close
	s.OnFullscreen, s.IsFullscreen = w.ToggleFullScreen, w.IsFullScreen
	s.SetAlwaysOnTop, s.IsAlwaysOnTop = w.SetAlwaysOnTop, w.IsAlwaysOnTop
	w.OnEnterFullScreen(w.Invalidate)
	w.OnLeaveFullScreen(w.Invalidate)
	w.OnMaximize(w.Invalidate)
	w.OnUnmaximize(w.Invalidate)
	w.Invalidate()
	return w
}
