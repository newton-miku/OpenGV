package desktopui

import (
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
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
	t.Background = style.RGB(0xFA, 0xFA, 0xFB)
	t.Border = style.RGB(0xE9, 0xEB, 0xEE)
	t.Text = colSessTitle
	t.TextMuted = style.RGB(0x70, 0x76, 0x7E)
	t.Accent = style.RGB(0xE5, 0xE9, 0xEE)
	t.AccentText = colSessTitle
	t.Danger = style.RGB(0xC8, 0x2F, 0x26)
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
	width, maxHeight               float32
	branchWidth, choiceWidth       float32
	rowHeight, gap, padY           float32
	displaySeparator, actionsFirst bool
}

// On a compact title bar the icon alone keeps the menu anchor close
// enough to the right edge to fit three columns below it.
func sessionControlButtonWidth(w float32) float32 {
	if w <= 640 {
		return 24
	}
	return 84
}

func (s *Session) controlLayout(w, h float32) sessionControlLayout {
	// Start-align the popup so the right edge clamps it, leaving
	// space for a submenu on the left.
	const edge = 4
	width := min(sessionControlWidth, max(1, w/2-edge))
	layout := sessionControlLayout{
		width:       width,
		branchWidth: width,
		choiceWidth: width,
		maxHeight:   max(1, h-2*edge),
		gap:         10,
		padY:        sessionControlPad,
	}
	// MyGo prefers the right if the submenu fits. Fill the space from
	// the trigger to the right margin, then make the third panel just
	// wider than that space so it opens on the left. This moves both
	// the visible panel and its hit bounds. If all three can't fit a
	// marked label and its detail, fold back over the first column.
	const extra, minColumn = 2, 136
	usable := w - 2*edge - extra
	right := sessionControlButtonWidth(w) + 8 + 3*sessionWindowButtonWidth(w) - edge
	first := min(sessionControlWidth, max(usable/3, right))
	if middle := min(sessionControlWidth, usable-2*first); middle >= minColumn {
		layout.width, layout.branchWidth, layout.choiceWidth = first, middle, first+extra
	}
	switch narrowest := min(layout.width, layout.branchWidth); {
	case narrowest < 150:
		// Keep a radio mark and both four-character policy labels visible.
		layout.gap = 2
	case narrowest < sessionControlWidth:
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

func (s *Session) controlCenterButton() {
	c := ui.Current()
	buttonWidth := func() float32 {
		return sessionControlButtonWidth(c.Size().Get().Width)
	}
	layout := func() sessionControlLayout {
		revision()
		size := c.Size().Get()
		return s.controlLayout(size.Width, size.Height)
	}
	ui.Themed(sessionControlTheme).Style(style.Background(colSessBar), style.Width(buttonWidth), style.Height(30), style.NoShrink(true)).Children(func() {
		open := ui.NewSignal(s.menuOpen)
		ui.Watch(revision, func(_, _ uint64) { open.Set(s.menuOpen) })
		ui.Watch(open.Get, func(on, _ bool) {
			if on {
				s.ResetInput()
				s.open, s.displayMenu = false, false
			}
		})
		btn := ui.ButtonBase().Style(style.Width(style.Fill), style.Height(style.Fill), style.Radius(5),
			style.Hover(style.Background(colSessHover)), style.Checked(style.Background(colSessOn))).
			Disabled(func() bool { revision(); return s.modalOpen() }).Checked(open).Label("控制中心").Tooltip("控制中心")

		// The menu keeps its opening styles. Reopen only the popup on
		// layout changes, keeping the trigger and its access ID mounted.
		btn.PopoverMenuButton(func(m *ui.Menu) {
			l := layout()
			pad := min(sessionControlPad, (l.rowHeight-sessionControlIcon)/2)
			m.Style(style.Width(l.width), style.MinWidth(0), style.MaxHeight(l.maxHeight),
				style.Padding(l.padY, sessionControlPad), style.Radius(8),
				style.Shadow(style.BoxShadow{Y: 12, Blur: 30, Spread: -8, Color: colMenuShade}))
			// The hovered row's aim region needs precedence over siblings,
			// while the child popup always stays above the entire panel.
			m.ItemStyle(style.Height(l.rowHeight), style.MinHeight(l.rowHeight), style.Padding(pad, l.gap),
				style.Gap(l.gap), style.Radius(4), style.Hover(style.ZIndex(1)))
			s.controlCenterMenu(m, l)
		}, ui.PopoverMenuButtonOptions{Placement: ui.Placement{Align: style.Start, Offset: 5}, Open: open})
		reopen := false
		ui.Watch(layout, func(_, _ sessionControlLayout) {
			if open.Peek() {
				reopen = true
				open.Set(false)
			}
		})
		ui.Watch(open.Get, func(on, _ bool) {
			if !on && reopen {
				reopen = false
				open.Set(s.menuOpen)
				return
			}
			if s.menuOpen != on {
				s.menuOpen = on
				Refresh()
			}
		})
		btn.Children(func() {
			ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
				chromeIcon(iconControl, 18, colSessTitle)
				ui.Show(func() bool { return buttonWidth() > 24 }, func() {
					ui.Text("控制中心").Style(style.FontSize(12), style.TextColor(colSessTitle), style.SingleLine(true))
				})
			})
		})
	})
}

func (s *Session) controlCenterMenu(m *ui.Menu, layout sessionControlLayout) {
	c := ui.Current()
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
		glyphs := ui.Shape(label+key, ui.Font{Size: sessionControlTheme.FontSize})
		if n := len(glyphs); n > 0 && glyphs[n-1].X+glyphs[n-1].Advance > textWidth {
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
		next := m.Item(label).Icon(menuSwitch).Trailing(hint(label, shortcut.NextDisplay)).Disabled(s.displaySwitchBusy())
		if s.StreamChanging {
			next.Tooltip("正在调整传输分辨率")
		} else if s.DisplayBusy {
			next.Tooltip("正在等待新显示屏的首帧")
		}
		next.OnClick(action(func() {
			if !s.displaySwitchBusy() && !s.Ended && s.OnSwitchDisplay != nil {
				s.menuOpen = false
				s.OnSwitchDisplay()
			}
		}))
	}
	if layout.displaySeparator {
		m.Separator()
	}
	m.Submenu("分辨率", func(sub *ui.Menu) {
		sub.Item("接收分辨率").Trailing(sessDash(s.currentStats().Resolution)).Disabled(true)
		if s.OnStreamSize != nil && !s.ViewOnly && !s.Ended {
			s.streamChoices(sub)
		}
		sub.Separator()
		s.scaleChoices(sub)
	}).Icon(menuResolution).Tooltip("传输分辨率与本机缩放分开调整，不改被控端屏幕设置")
	layout.branch(m, "画质", func(sub *ui.Menu) {
		s.qualityMenu(sub, layout)
	}).Icon(menuQuality)
	m.Submenu("窗口", func(sub *ui.Menu) {
		canFit := func() bool {
			return s.OnFitWindow != nil && s.hasFrame() && s.FrameWidth > 0 && s.FrameHeight > 0 && !s.Ended &&
				!s.DisplayBusy && (s.IsFullscreen == nil || !s.IsFullscreen()) &&
				(s.Window.IsMaximized == nil || !s.Window.IsMaximized())
		}
		sub.Item("适应画面比例").Disabled(!canFit()).Tooltip("调整本机窗口大小以减少黑边").OnClick(action(func() {
			if canFit() {
				s.ResetInput()
				s.OnFitWindow()
			}
		}))
		const label = "显示标题栏"
		sub.Item(label).Checked(!s.controlBarHidden).Trailing(hint(label, shortcut.ControlBar)).
			Tooltip("窗口模式生效；隐藏时将指针停在屏幕顶部中央可临时查看").OnClick(action(s.ToggleControlBar))
		pinned := s.IsAlwaysOnTop != nil && s.IsAlwaysOnTop()
		sub.Item("窗口置顶").Checked(pinned).Disabled(s.SetAlwaysOnTop == nil || s.IsAlwaysOnTop == nil).OnClick(action(func() {
			if s.SetAlwaysOnTop != nil && s.IsAlwaysOnTop != nil {
				s.SetAlwaysOnTop(!s.IsAlwaysOnTop())
			}
		}))
	}).Icon(menuWindow)
	m.Submenu("声音", func(sub *ui.Menu) {
		mute := sub.Item("静音远端声音").Checked(s.AudioMuted).Disabled(!s.AudioReady || s.OnAudioMute == nil || s.Ended)
		if !s.AudioReady || s.OnAudioMute == nil || s.Ended {
			mute.Tooltip("当前会话没有可播放的远端音频")
		}
		mute.OnClick(action(func() {
			if s.AudioReady && s.OnAudioMute != nil && !s.Ended {
				s.AudioMuted = !s.AudioMuted
				s.OnAudioMute(s.AudioMuted)
			}
		}))
	}).Icon(menuSound)
	m.Submenu("安全", func(sub *ui.Menu) {
		status, _ := s.protectionBadge()
		sub.Item("连接保护").Trailing(status).Disabled(true)
		sub.Item("查看连接信息").OnClick(action(s.openConnectionInfo))
		sub.Item("复制连接信息").Disabled(s.Conn.Transport == "").OnClick(func() {
			if s.Conn.Transport == "" {
				return
			}
			lines := []string{"设备：" + s.peerLabel()}
			for _, f := range s.connectionFields() {
				lines = append(lines, f[0]+"："+sessDash(f[1]))
			}
			c.WriteClipboard(strings.Join(lines, "\n"))
		})
	}).Icon(menuShield)
	layout.branch(m, "外设", func(sub *ui.Menu) {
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
			layout.choices(sub, "鼠标", len(mousePolicies), false, func(m *ui.Menu) {
				for i, label := range mousePolicies {
					mode := mousePolicy(i)
					m.Item(label).Radio(s.mouse.policy == mode).OnClick(action(func() {
						if s.inputAvailable() && s.OnCaptureMouse != nil {
							s.setMousePolicy(mode)
						}
					}))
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
		} else {
			keymap.OnClick(action(s.askKeymap))
		}
	}).Icon(menuDevice)
	m.Submenu("电源", func(sub *ui.Menu) {
		powerItem(sub, s, "重启被控端", power.Restart, s.OnRestartDevice)
		powerItem(sub, s, "关闭被控端", power.Shutdown, s.OnShutdownDevice)
	}).Icon(menuPower)
	m.Submenu("工具", func(sub *ui.Menu) {
		sub.Item("显示网络状态").Checked(s.ShowStats).OnClick(action(func() { s.setStatsVisible(!s.ShowStats) }))
		tool := func(label string, open func()) {
			available := !s.ViewOnly && !s.Ended && open != nil
			sub.Item(label).Disabled(!available).OnClick(action(func() {
				if !s.ViewOnly && !s.Ended && open != nil {
					open()
				}
			}))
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
	m.Item("远控选项").Icon(menuOptions).OnClick(action(s.openOptionsPanel))
	m.Separator()
	full := "全屏"
	if s.IsFullscreen != nil && s.IsFullscreen() {
		full = "退出全屏"
	}
	m.Item(full).ID("fullscreen").Icon(menuFull).Tooltip("全屏时将指针停在屏幕顶部中央可临时查看标题栏").Trailing(hint(full, shortcut.Fullscreen)).
		Disabled(s.OnFullscreen == nil).OnClick(action(s.toggleFullscreen))
	exit := "退出远控"
	if s.ViewOnly {
		exit = "退出观看"
	}
	m.Item(exit).ID("exit-session").Icon(menuExit).Trailing(hint(exit, shortcut.Disconnect)).
		Danger().Disabled(s.OnDisconnect == nil).OnClick(action(s.OnDisconnect))
}

func (s *Session) openConnectionInfo() {
	// Opening the panel disarms and clears the sender queue. Keep the
	// pre-open aggregate readable until this instance of the panel closes.
	s.panelInputWait, s.panelInputWrite = s.Stats.InputWaitP95, s.Stats.InputWriteP95
	s.ResetInput()
	s.menuOpen, s.displayMenu, s.open = false, false, true
}

type sessionChord struct {
	mods ui.Modifiers
	key  ui.Key
}

func (s *Session) controlCommand(cmd shortcut.Action) func() {
	switch cmd {
	case shortcut.Fullscreen:
		return s.fullscreenAction()
	case shortcut.NextDisplay:
		if !s.Ended && !s.displaySwitchBusy() {
			return s.OnSwitchDisplay
		}
	case shortcut.ControlBar:
		return s.ToggleControlBar
	case shortcut.Disconnect:
		return s.OnDisconnect
	}
	return nil
}

// Return only active bindings. The canvas must pair releases with the
// presses this window claimed, including presses before the canvas focused.
func (s *Session) controlShortcuts() (active [shortcut.ActionCount]sessionChord) {
	revision()
	bindings := s.Shortcuts.OrDefaults()
	for cmd := range shortcut.ActionCount {
		if s.controlCommand(cmd) != nil {
			if mods, key, err := shortcut.ParseToMyGo(bindings.Get(cmd)); err == nil {
				active[cmd] = sessionChord{mods, key}
			}
		}
	}
	return active
}

func (s *Session) bindControlShortcuts(active [shortcut.ActionCount]sessionChord) {
	c := ui.Current()
	for i, chord := range active {
		if chord.key == ui.KeyUnknown {
			continue
		}
		ui.Shortcut(chord.mods, chord.key, func() {
			if c.ShortcutRepeated() || s.modalOpen() {
				return
			}
			// Shift+Esc always releases a captured game mouse.
			if s.mouse.captured && chord.mods == ui.Shift && chord.key == ui.KeyEscape {
				s.ResetInput()
				Refresh()
				return
			}
			if run := s.controlCommand(shortcut.Action(i)); run != nil {
				s.menuOpen, s.open, s.displayMenu = false, false, false
				s.ResetInput()
				run()
				Refresh()
			}
		})
	}
}
