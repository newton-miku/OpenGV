package desktopui

import (
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"opengv/internal/power"
	"opengv/internal/shortcut"
)

const (
	sessionControlWidth = 260
	sessionControlPad   = 4
	sessionControlIcon  = 16 // MyGo menu icon or check mark
)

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

type sessionControlLayout struct {
	width, maxHeight, shift        float32
	rowHeight, gap, padY           float32
	displaySeparator, actionsFirst bool
}

func (s *Session) controlLayout(w, h float32) sessionControlLayout {
	// A submenu flips sides but can't slide across its parent. Shift the
	// root just far enough to fit a second panel on the left, narrowing
	// both only when they no longer fit even side by side.
	const edge = 4
	afterButton := 8 + 3*sessionWindowButtonWidth(w) // gap and window buttons in titleBar
	width := min(sessionControlWidth, max(1, w/2-edge))
	layout := sessionControlLayout{
		width:     width,
		maxHeight: max(1, h-2*edge),
		shift:     max(0, 2*width+edge+afterButton-w),
		gap:       10,
		padY:      sessionControlPad,
	}
	if width < sessionControlWidth {
		layout.gap = 5
	}

	// The main menu has 11 fixed rows plus up to two display commands.
	// Give up the extra divider and padding before moving the exit group.
	const baseRows, minRow = 11, 20
	rows := float32(baseRows)
	if s.canChooseDisplay() {
		rows++
	}
	if !s.Ended && s.OnSwitchDisplay != nil {
		rows++
	}
	separator := 1 + 2*sessionControlTheme.Space(1)
	room := h - SessionTitleBarHeight - edge - 2 - separator // border and final divider
	if rows > baseRows && room-2*layout.padY-separator >= rows*minRow {
		layout.displaySeparator = true
		room -= separator
	}
	if room-2*layout.padY < rows*minRow {
		layout.padY = 2
	}
	room -= 2 * layout.padY
	layout.actionsFirst = room < rows*minRow

	// The longest quality menu has 12 rows and three dividers. Unlike
	// the main menu it can use the full height beside its parent.
	qualityRoom := layout.maxHeight - 2 - 2*layout.padY - 3*separator
	layout.rowHeight = max(minRow, min(30, room/rows, qualityRoom/12))
	return layout
}

func (s *Session) controlCenterButton(c *ui.Context) {
	w, h := c.Size()
	// The display tabs don't shrink. Leave room for the connection button
	// beside them; keep the same label, tooltip and menu anchor.
	buttonWidth := float32(84)
	compact := w < 480 || w <= 640 && s.canChooseDisplay()
	if compact {
		buttonWidth = 24
	}
	ui.Themed(c, sessionControlTheme).Background(colSessBar).Size(buttonWidth, 30).Shrink(0).Children(func() {
		btn := ui.ButtonBase(c).Fill().Radius(5).Disabled(s.modalOpen()).Label("控制中心").Tooltip("控制中心")
		wasOpen := s.menuOpen
		layout := s.controlLayout(w, h)
		btn.PopoverMenuButton(func(m *ui.Menu) { s.controlCenterMenu(c, m, layout) }, ui.PopoverMenuButtonOptions{
			At: ui.AnchorBottomEnd, Self: ui.AnchorTop, Open: &s.menuOpen,
			Panel: func(p ui.Element) {
				// Anchor by the center so MyGo doesn't flip the root before
				// we align its right edge. Leave side-attached submenus alone.
				if _, self := p.AttachedAnchors(); self == ui.AnchorTop {
					p.Left(layout.shift - layout.width/2)
				}
				p.Width(layout.width).MinWidth(0).MaxHeight(layout.maxHeight).
					Padding(layout.padY, sessionControlPad).Radius(8).KeepScrollbars(true).
					NoShadow().Shadow(0, 12, 30, -8, colMenuShade)
			},
			Item: func(row ui.Element) {
				pad := min(sessionControlPad, (layout.rowHeight-sessionControlIcon)/2)
				row.Height(layout.rowHeight).Padding(pad, layout.gap).Gap(layout.gap).Radius(4)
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
				if !compact {
					ui.Text(c, "控制中心").FontSize(12).TextColor(colSessTitle).SingleLine()
				}
			})
		})
	})
}

func (s *Session) controlCenterMenu(c *ui.Context, m *ui.Menu, layout sessionControlLayout) {
	bindings := s.Shortcuts.OrDefaults()
	// Trailing text doesn't shrink. Prefer the command to its shortcut
	// if the two would compete for space in a narrow column.
	textWidth := layout.width - 2*(1+sessionControlPad) - sessionControlIcon
	textWidth -= 4*layout.gap + sessionControlTheme.Space(4) // row padding, two gaps and trailing margin
	hint := func(label string, action shortcut.Action) string {
		raw := bindings.Get(action)
		if raw == shortcut.Unbound {
			return ""
		}
		key := displayedBinding(raw)
		text, _ := c.MeasureText(0, ui.Span{Text: label + key, Size: sessionControlTheme.FontSize})
		if text > textWidth {
			return ""
		}
		return key
	}
	m.MaxWidth(layout.width)
	// Keep options, fullscreen and exit visible without scrolling.
	if layout.actionsFirst {
		s.controlCenterActions(m, hint)
		m.Separator()
	}
	// The application picker already has a dedicated title button. Avoid
	// duplicating it here, or offering screen switching to a single display.
	if s.canChooseDisplay() {
		m.Submenu(s.screenLabel(), s.displayChoices).ID("current-display").Icon(menuDisplay)
	}
	if !s.Ended && s.OnSwitchDisplay != nil {
		const label = "切换下一个屏幕"
		next := m.Item(label).Icon(menuSwitch).Trailing(hint(label, shortcut.NextDisplay)).Disabled(s.DisplayBusy)
		if s.DisplayBusy {
			next.Tooltip("正在等待新显示屏的首帧")
		}
		if next.Chosen() && !s.DisplayBusy && !s.Ended {
			s.OnSwitchDisplay()
		}
	}
	if layout.displaySeparator {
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
		const label = "显示标题栏"
		if sub.Item(label).Checked(!s.controlBarHidden).Trailing(hint(label, shortcut.ControlBar)).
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
	if !layout.actionsFirst {
		s.controlCenterActions(m, hint)
	}
}

func (s *Session) controlCenterActions(m *ui.Menu, hint func(string, shortcut.Action) string) {
	if m.Item("远控选项").Icon(menuOptions).Chosen() {
		s.openOptionsPanel()
	}
	m.Separator()
	full := "全屏"
	if s.IsFullscreen != nil && s.IsFullscreen() {
		full = "退出全屏"
	}
	if m.Item(full).ID("fullscreen").Icon(menuFull).Tooltip("全屏时将指针停在屏幕顶部中央可临时查看标题栏").Trailing(hint(full, shortcut.Fullscreen)).
		Disabled(s.OnFullscreen == nil).Chosen() {
		s.toggleFullscreen()
	}
	exit := "退出远控"
	if s.ViewOnly {
		exit = "退出观看"
	}
	if m.Item(exit).ID("exit-session").Icon(menuExit).Trailing(hint(exit, shortcut.Disconnect)).Danger().Disabled(s.OnDisconnect == nil).Chosen() && s.OnDisconnect != nil {
		s.OnDisconnect()
	}
}

func (s *Session) openConnectionInfo() {
	// Opening the panel disarms and clears the sender queue. Keep the
	// pre-open aggregate readable until this instance of the panel closes.
	s.panelInputWait, s.panelInputWrite = s.Stats.InputWaitP95, s.Stats.InputWriteP95
	s.menuOpen, s.displayMenu, s.open = false, false, true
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
