package desktopui

import (
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"opengv/internal/power"
	"opengv/internal/shortcut"
)

const sessionControlWidth = 260

var sessionControlTheme = func() *ui.Theme {
	t := ui.LightTheme()
	t.Background = ui.RGB(0xFA, 0xFA, 0xFB)
	t.Border = ui.RGB(0xE9, 0xEB, 0xEE)
	t.Text = colSessTitle
	t.TextMuted = ui.RGB(0x70, 0x76, 0x7E)
	t.Accent = ui.RGB(0xE5, 0xE9, 0xEE)
	t.AccentText = colSessTitle
	t.Danger = ui.RGB(0xC8, 0x2F, 0x26)
	t.FontSize = 13
	return t
}()

func sessionMenuIcon(svg *ui.SVG) *mygo.MenuIcon {
	icon, err := mygo.NewMenuIconSVG(svg, true)
	if err != nil {
		panic(err) // Only static, in-package SVGs are used here.
	}
	return icon
}

var (
	menuDisplay    = sessionMenuIcon(iconMonitor)
	menuSwitch     = sessionMenuIcon(lineIcon(`<rect x="3" y="4" width="18" height="13" rx="2"/><path d="M9 20h7m1-9h5m-2.5-2.5L22 11l-2.5 2.5"/>`))
	menuResolution = sessionMenuIcon(lineIcon(`<rect x="3" y="5" width="18" height="14" rx="2"/><path d="M7 11V9h3m4 6h3v-2"/>`))
	menuQuality    = sessionMenuIcon(lineIcon(`<rect x="3" y="4" width="18" height="16" rx="2"/><path d="m3 16 6-5 4 3 4-5 4 2M7 8h.2"/>`))
	menuWindow     = sessionMenuIcon(iconWindows)
	menuSound      = sessionMenuIcon(lineIcon(`<path d="M3 9h4l5-4v14l-5-4H3zm12 0a4 4 0 0 1 0 6m2-8a7 7 0 0 1 0 10"/>`))
	menuShield     = sessionMenuIcon(lineIcon(`<path d="M12 3c2.6 2.1 5.6 2.8 8 3.2v4.1c0 5.2-3.1 8.5-8 10.7-4.9-2.2-8-5.5-8-10.7V6.2c2.4-.4 5.4-1.1 8-3.2Zm-2.6 8.8 2 2.2 3.5-4.4"/>`))
	menuDevice     = sessionMenuIcon(iconKeyboard)
	menuPower      = sessionMenuIcon(lineIcon(`<path d="M12 3v9"/><path d="M6.4 6.4a8 8 0 1 0 11.2 0"/>`))
	menuTools      = sessionMenuIcon(lineIcon(`<path d="m12 3 8 4.4v9.2L12 21l-8-4.4V7.4L12 3zm0 9 8-4.6M12 12 4 7.4m8 4.6v9"/>`))
	menuOptions    = sessionMenuIcon(iconSettings)
	menuFull       = sessionMenuIcon(iconFullScreen)
	menuExit       = sessionMenuIcon(iconDisconnect)
)

func (s *Session) controlCenterButton(c *ui.Context) {
	ui.Themed(c, sessionControlTheme).Background(colSessBar).Size(84, 30).Shrink(0).Children(func() {
		btn := ui.ButtonBase(c).Fill().Radius(5).Disabled(s.modalOpen()).Label("控制中心").Tooltip("控制中心")
		wasOpen := s.menuOpen
		btn.PopoverMenuButton(func(m *ui.Menu) { s.controlCenterMenu(c, m) }, ui.PopoverMenuButtonOptions{
			At: ui.AnchorBottomEnd, Self: ui.AnchorTopEnd, Open: &s.menuOpen,
			Panel: func(p ui.Element) {
				p.Width(sessionControlWidth).MinWidth(0).Padding(4).Radius(8).
					NoShadow().Shadow(0, 12, 30, -8, colMenuShade)
			},
			Item: func(row ui.Element) {
				row.Height(30).Padding(4, 10).Gap(10).Radius(4)
			},
		})
		if s.menuOpen && !wasOpen {
			s.ResetInput()
			s.open, s.displayMenu = false, false
		}
		if s.menuOpen {
			btn.Background(colSessOn)
		} else if btn.Hovered() {
			btn.Background(colSessHover)
		}
		btn.Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
				chromeIcon(c, iconControl, 18, colSessTitle)
				ui.Text(c, "控制中心").FontSize(12).TextColor(colSessTitle).SingleLine()
			})
		})
	})
}

func (s *Session) controlCenterMenu(c *ui.Context, m *ui.Menu) {
	bindings := s.Shortcuts.OrDefaults()
	m.MaxWidth(sessionControlWidth)
	// The application picker already has a dedicated title button. Avoid
	// duplicating it here, or offering screen switching to a single display.
	if s.canChooseDisplay() || !s.Ended && s.OnSwitchDisplay != nil {
		if s.canChooseDisplay() {
			m.Submenu(s.screenLabel(), s.displayChoices).ID("current-display").Icon(menuDisplay)
		}
		if s.OnSwitchDisplay != nil {
			next := m.Item("切换下一个屏幕").Icon(menuSwitch).Trailing(sessionShortcutLabel(bindings.NextDisplay)).
				Disabled(s.DisplayBusy)
			if s.DisplayBusy {
				next.Tooltip("正在等待新显示屏的首帧")
			}
			if next.Chosen() && !s.DisplayBusy && !s.Ended {
				s.OnSwitchDisplay()
			}
		}
		m.Separator()
	}
	m.Submenu("分辨率", func(sub *ui.Menu) {
		sub.Item("接收分辨率").Trailing(sessDash(s.currentStats().Resolution)).Disabled(true)
		sub.Separator()
		s.scaleChoices(sub)
	}).Icon(menuResolution).Tooltip("仅调整本机画面缩放，不改被控端显示设置")
	m.Submenu("画质", s.qualityMenu).Icon(menuQuality)
	m.Submenu("窗口", func(sub *ui.Menu) {
		canFit := s.OnFitWindow != nil && s.Frame != nil && s.FrameWidth > 0 && s.FrameHeight > 0 && !s.Ended &&
			!s.DisplayBusy && (s.IsFullscreen == nil || !s.IsFullscreen()) &&
			(s.Window.IsMaximized == nil || !s.Window.IsMaximized())
		if sub.Item("适应画面比例").Disabled(!canFit).Tooltip("调整本机窗口大小以减少黑边").Chosen() && canFit {
			s.ResetInput()
			s.OnFitWindow()
		}
		if sub.Item("显示标题栏").Checked(!s.controlBarHidden).Trailing(sessionShortcutLabel(bindings.ControlBar)).
			Tooltip("窗口模式生效；隐藏时将指针停在屏幕顶部中央可临时查看").Chosen() {
			s.ToggleControlBar()
		}
		pinned := s.IsAlwaysOnTop != nil && s.IsAlwaysOnTop()
		if sub.Item("窗口置顶").Checked(pinned).Disabled(s.SetAlwaysOnTop == nil || s.IsAlwaysOnTop == nil).Chosen() && s.SetAlwaysOnTop != nil {
			s.SetAlwaysOnTop(!pinned)
		}
	}).Icon(menuWindow)
	m.Submenu("声音", func(sub *ui.Menu) {
		mute := sub.Item("静音远端声音").Checked(s.AudioMuted).Disabled(!s.AudioReady || s.OnAudioMute == nil || s.Ended)
		if !s.AudioReady || s.OnAudioMute == nil || s.Ended {
			mute.Tooltip("当前会话没有可播放的远端音频")
		}
		if mute.Chosen() && s.AudioReady && s.OnAudioMute != nil && !s.Ended {
			s.AudioMuted = !s.AudioMuted
			s.OnAudioMute(s.AudioMuted)
		}
	}).Icon(menuSound)
	m.Submenu("安全", func(sub *ui.Menu) {
		status, _ := s.protectionBadge()
		sub.Item("连接保护").Trailing(status).Disabled(true)
		if sub.Item("查看连接信息").Chosen() {
			s.openConnectionInfo()
		}
		if sub.Item("复制连接信息").Disabled(s.Conn.Transport == "").Chosen() && s.Conn.Transport != "" {
			lines := []string{"设备：" + s.peerLabel()}
			for _, f := range s.connectionFields() {
				lines = append(lines, f[0]+"："+sessDash(f[1]))
			}
			c.WriteClipboard(strings.Join(lines, "\n"))
		}
	}).Icon(menuShield)
	m.Submenu("外设", func(sub *ui.Menu) {
		status := "等待会话就绪"
		if s.Ended {
			status = "会话已结束"
		} else if s.ViewOnly {
			status = "仅观看"
		} else if s.inputAvailable() {
			status = "点击画面启用"
			if s.inputArmed {
				status = "已启用"
			}
		}
		sub.Item("键盘").Trailing(status).Disabled(true)
		if s.OnCaptureMouse != nil && s.inputAvailable() {
			sub.Submenu("鼠标", func(m *ui.Menu) {
				for i, label := range mousePolicies {
					mode := mousePolicy(i)
					if m.Item(label).Radio(s.mouse.policy == mode).Chosen() && s.inputAvailable() && s.OnCaptureMouse != nil {
						s.setMousePolicy(mode)
					}
				}
			}).Trailing(mousePolicies[s.mouse.policy])
		} else {
			sub.Item("鼠标").Trailing(status).Disabled(true)
		}
		// Key mapping edits what this side sends, so it needs a control channel
		// but nothing from the host; a watching session stays disabled with why.
		keymap := sub.Item("按键映射…")
		if tip := s.keymapMenuTip(); tip != "" {
			keymap.Disabled(true).Tooltip(tip)
		} else if keymap.Chosen() {
			s.askKeymap()
		}
	}).Icon(menuDevice)
	m.Submenu("电源", func(sub *ui.Menu) {
		powerItem(sub, s, "重启被控端", power.Restart, s.OnRestartDevice)
		powerItem(sub, s, "关闭被控端", power.Shutdown, s.OnShutdownDevice)
	}).Icon(menuPower)
	m.Submenu("工具", func(sub *ui.Menu) {
		if sub.Item("显示网络状态").Checked(s.ShowStats).Chosen() {
			s.setStatsVisible(!s.ShowStats)
		}
		tool := func(label string, open func()) {
			available := !s.ViewOnly && !s.Ended && open != nil
			if sub.Item(label).Disabled(!available).Chosen() && available {
				open()
			}
		}
		tool("远程终端", s.OnOpenTerminal)
		tool("端口映射", s.OnOpenPortMap)
		tool("文件传输", s.OnOpenFiles)
	}).Icon(menuTools)
	if m.Item("远控选项").Icon(menuOptions).Chosen() {
		s.openOptionsPanel()
	}
	m.Separator()
	full := "全屏"
	if s.IsFullscreen != nil && s.IsFullscreen() {
		full = "退出全屏"
	}
	if m.Item(full).ID("fullscreen").Icon(menuFull).Tooltip("全屏时将指针停在屏幕顶部中央可临时查看标题栏").Trailing(sessionShortcutLabel(bindings.Fullscreen)).
		Disabled(s.OnFullscreen == nil).Chosen() {
		s.toggleFullscreen()
	}
	exit := "退出远控"
	if s.ViewOnly {
		exit = "退出观看"
	}
	if m.Item(exit).ID("exit-session").Icon(menuExit).Trailing(sessionShortcutLabel(bindings.Disconnect)).Danger().Disabled(s.OnDisconnect == nil).Chosen() && s.OnDisconnect != nil {
		s.OnDisconnect()
	}
}

func (s *Session) openConnectionInfo() {
	// Opening the panel disarms and clears the sender queue. Keep the
	// pre-open aggregate readable until this instance of the panel closes.
	s.panelInputWait, s.panelInputWrite = s.Stats.InputWaitP95, s.Stats.InputWriteP95
	s.menuOpen, s.displayMenu, s.open = false, false, true
}

func sessionShortcutLabel(raw string) string {
	if raw == shortcut.Unbound {
		return ""
	}
	return displayedBinding(raw)
}

type sessionChord struct {
	mods ui.Modifiers
	key  ui.Key
}

// Return exactly the shortcuts registered this frame. The input capture must
// pair releases only with presses this window claimed, not disabled actions.
func (s *Session) controlShortcuts(c *ui.Context) (active [shortcut.ActionCount]sessionChord) {
	bindings := s.Shortcuts.OrDefaults()
	dispatch := func(action shortcut.Action, run func()) {
		if run == nil {
			return
		}
		mods, key, err := shortcut.ParseToMyGo(bindings.Get(action))
		if err != nil {
			return
		}
		active[action] = sessionChord{mods, key}
		if !c.Shortcut(mods, key) || c.ShortcutRepeated() {
			return
		}
		// The canvas can acquire the mouse later in the frame that
		// registered this shortcut. Resolve the conflict on delivery.
		if s.mouse.captured && mods == ui.Shift && key == ui.KeyEscape {
			s.ResetInput()
			return
		}
		s.menuOpen, s.open, s.displayMenu = false, false, false
		s.ResetInput()
		run()
	}
	dispatch(shortcut.Fullscreen, s.fullscreenAction())
	if !s.Ended && !s.DisplayBusy {
		dispatch(shortcut.NextDisplay, s.OnSwitchDisplay)
	}
	// Also register the recovery shortcut when its control bar is hidden.
	dispatch(shortcut.ControlBar, s.ToggleControlBar)
	dispatch(shortcut.Disconnect, s.OnDisconnect)
	return active
}
