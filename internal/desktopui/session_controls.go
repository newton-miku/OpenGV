package desktopui

import (
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"opengv/internal/power"
	"opengv/internal/shortcut"
)

const sessionControlWidth = 280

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
	menuDisplay = sessionMenuIcon(iconMonitor)
	menuSwitch  = sessionMenuIcon(lineIcon(`<rect x="3" y="4" width="18" height="13" rx="2"/><path d="M9 20h7m1-9h5m-2.5-2.5L22 11l-2.5 2.5"/>`))
	menuQuality = sessionMenuIcon(lineIcon(`<rect x="3" y="4" width="18" height="16" rx="2"/><path d="m3 16 6-5 4 3 4-5 4 2M7 8h.2"/>`))
	menuWindow  = sessionMenuIcon(iconWindows)
	menuSound   = sessionMenuIcon(lineIcon(`<path d="M3 9h4l5-4v14l-5-4H3zm12 0a4 4 0 0 1 0 6m2-8a7 7 0 0 1 0 10"/>`))
	menuShield  = sessionMenuIcon(lineIcon(`<path d="M12 3c2.6 2.1 5.6 2.8 8 3.2v4.1c0 5.2-3.1 8.5-8 10.7-4.9-2.2-8-5.5-8-10.7V6.2c2.4-.4 5.4-1.1 8-3.2Zm-2.6 8.8 2 2.2 3.5-4.4"/>`))
	menuDevice  = sessionMenuIcon(iconKeyboard)
	menuPower   = sessionMenuIcon(lineIcon(`<path d="M12 3v9"/><path d="M6.4 6.4a8 8 0 1 0 11.2 0"/>`))
	menuTools   = sessionMenuIcon(lineIcon(`<path d="m12 3 8 4.4v9.2L12 21l-8-4.4V7.4L12 3zm0 9 8-4.6M12 12 4 7.4m8 4.6v9"/>`))
	menuMore    = sessionMenuIcon(iconMore)
	menuFull    = sessionMenuIcon(iconFullScreen)
	menuExit    = sessionMenuIcon(iconDisconnect)
)

func (s *Session) controlCenterButton(c *ui.Context) {
	ui.Themed(c, sessionControlTheme).Size(84, 30).Shrink(0).Children(func() {
		btn := ui.ButtonBase(c).Fill().Radius(5).Label("控制中心").Tooltip("控制中心")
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
	m.Submenu(s.screenLabel(), func(sub *ui.Menu) {
		if len(s.Displays) < 2 || s.OnSelectDisplay == nil || s.Ended {
			sub.Item("当前显示屏").Trailing(s.screenLabel()).Disabled(true)
			return
		}
		s.displayChoices(sub)
	}).ID("current-display").Icon(menuDisplay)

	if s.OnAppWindows != nil && !s.ViewOnly && !s.Ended && m.Item("独立窗口").Icon(menuWindow).Chosen() {
		s.OnAppWindows()
	}
	next := m.Item("切换下一个屏幕").Icon(menuSwitch).Trailing(sessionShortcutLabel(bindings.NextDisplay)).
		Disabled(s.OnSwitchDisplay == nil || s.Ended || s.DisplayBusy)
	if s.DisplayBusy {
		next.Tooltip("正在等待新显示屏的首帧")
	} else if s.OnSwitchDisplay == nil || s.Ended {
		next.Tooltip("当前会话没有可切换的显示屏")
	}
	if next.Chosen() && s.OnSwitchDisplay != nil && !s.Ended && !s.DisplayBusy {
		s.OnSwitchDisplay()
	}
	m.Separator()
	m.Submenu("画质", s.qualityMenu).Icon(menuQuality)
	m.Submenu("窗口", func(sub *ui.Menu) {
		s.scaleChoices(sub)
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
	}).Icon(menuShield)
	m.Submenu("外设", func(sub *ui.Menu) {
		status := "等待会话就绪"
		if s.ViewOnly {
			status = "仅观看"
		} else if s.inputAvailable() {
			status = "点击画面启用"
			if s.inputArmed {
				status = "已启用"
			}
		}
		sub.Item("键盘").Trailing(status).Disabled(true)
		if s.OnCaptureMouse != nil && s.inputAvailable() {
			status = mousePolicies[s.mouse.policy]
		}
		sub.Item("鼠标").Trailing(status).Disabled(true)
		sub.Item("手柄").Disabled(true).Tooltip("当前会话未接入手柄")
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
		if sub.Item("显示统计球").Checked(s.ShowStats).Chosen() {
			s.ShowStats = !s.ShowStats
		}
		if sub.Item("远程终端").Disabled(s.OnOpenTerminal == nil).Chosen() && s.OnOpenTerminal != nil {
			s.OnOpenTerminal()
		}
		if sub.Item("端口映射").Disabled(s.OnOpenPortMap == nil).Chosen() && s.OnOpenPortMap != nil {
			s.OnOpenPortMap()
		}
		if sub.Item("文件传输").Disabled(s.OnOpenFiles == nil).Chosen() && s.OnOpenFiles != nil {
			s.OnOpenFiles()
		}
	}).Icon(menuTools)
	m.Submenu("更多", func(sub *ui.Menu) {
		if sub.Item("复制连接信息").Disabled(s.Conn.Transport == "").Chosen() && s.Conn.Transport != "" {
			lines := []string{"设备：" + s.peerLabel()}
			for _, f := range s.connectionFields() {
				lines = append(lines, f[0]+"："+sessDash(f[1]))
			}
			c.WriteClipboard(strings.Join(lines, "\n"))
		}
	}).Icon(menuMore)
	m.Separator()
	full := "全屏"
	if s.IsFullscreen != nil && s.IsFullscreen() {
		full = "退出全屏"
	}
	if m.Item(full).ID("fullscreen").Icon(menuFull).Trailing(sessionShortcutLabel(bindings.Fullscreen)).
		Disabled(s.OnFullscreen == nil).Chosen() && s.OnFullscreen != nil {
		s.OnFullscreen()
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
	s.menuOpen, s.open = false, true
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
		if err != nil || s.mouse.captured && mods == ui.Shift && key == ui.KeyEscape {
			return
		}
		active[action] = sessionChord{mods, key}
		if !c.Shortcut(mods, key) || c.ShortcutRepeated() {
			return
		}
		s.menuOpen, s.open, s.displayMenu = false, false, false
		s.ResetInput()
		run()
	}
	dispatch(shortcut.Fullscreen, s.OnFullscreen)
	if !s.Ended && !s.DisplayBusy {
		dispatch(shortcut.NextDisplay, s.OnSwitchDisplay)
	}
	// Also register the recovery shortcut when its control bar is hidden.
	dispatch(shortcut.ControlBar, s.ToggleControlBar)
	dispatch(shortcut.Disconnect, s.OnDisconnect)
	return active
}
