package desktopui

import "github.com/egoist/mygo/ui"

var sessPinIcon = lineIcon(`<path d="M12 21v-4M8 3h8l-1 5 3 3v2H6v-2l3-3z"/>`)

// The application owns the entire client area. Local controls are siblings of
// the remote surface, never part of its focus chain or coordinate transform.
type AppWindowView struct {
	Surface                    Session
	Pinned, InputBlocked       bool
	CanResize, LocalScaleOnly  bool
	Desktop, TogglePin, Picker func()
	// OnText is set only for an approved peer advertising per-window commits.
	OnText                   func(string)
	physicalKeys, barVisible bool
}

func (v *AppWindowView) View(c *ui.Context) {
	s := &v.Surface
	width, height := c.Size()
	root := ui.Box(c).Fill().Background(colSessCanvas)
	x, y, over := root.PointerPosition()
	root.Children(func() {
		canvas := ui.Box(c.Key("surface")).Fill().Center()
		// Do not cover an application's own menus, caption buttons or tabs
		// unless the pointer deliberately enters the top-center hot area.
		barWidth := min(float32(406), width-16)
		hot := min(float32(96), width/5)
		if v.barVisible {
			hot = barWidth/2 + 8
		}
		near := over && x >= width/2-hot && x <= width/2+hot && y >= 0 && (y <= 18 || v.barVisible && y < 52)
		v.barVisible = s.Frame == nil || s.menuOpen || near && !canvas.Pressed()
		canvas = s.inputCanvas(c, canvas, v)
		var box, caret ui.Rect
		if s.inputArmed {
			if _, _, inside := s.inputPosition(width, height, x, y); over && inside && !v.InputBlocked {
				canvas.Cursor(s.appKeys.shape)
			}
			if v.localIME() {
				box, caret = s.compositionBounds(c)
				canvas.InputMethod(true).TextCaret(caret)
			}
		}
		canvas.Children(func() {
			if s.Frame == nil {
				ui.Text(c, s.Status).FontSize(13).TextColor(colSessInk).PassThrough()
				return
			}
			ui.Image(c, s.Frame).Fill().Fit(s.videoFit()).PassThrough()
			if s.appKeys.preedit != "" && v.localIME() {
				s.appKeys.drawComposition(c, box, caret)
			}
			if v.InputBlocked || s.appKeys.rejected {
				ui.Box(c).Absolute().Bottom(12).Center().Padding(7, 12).Radius(6).Background(colStatLayer).PassThrough().Children(func() {
					hint := "输入受阻，请将远端应用置前再单击"
					if !v.InputBlocked {
						hint = "文字未发送，请分段输入单行文字"
					}
					ui.Text(c, hint).FontSize(12).TextColor(colWhite).PassThrough()
				})
			}
		})
		if v.barVisible {
			v.capsule(c.Key("app-controls"), width, barWidth)
		}
	})
}

var appGripIcon = lineIcon(`<path d="M8 5h.1M16 5h.1M8 12h.1M16 12h.1M8 19h.1M16 19h.1" stroke-width="3"/>`)

func (v *AppWindowView) capsule(c *ui.Context, width, barWidth float32) {
	s := &v.Surface
	// Cache only the small local overlay: video updates can reuse the shadow,
	// icons and text without copying the full-size frame into another layer.
	ui.Row(c).Cache().Absolute().Top(8).Left((width-barWidth)/2).Width(barWidth).Height(34).PaddingX(5).Gap(2).
		AlignItems(ui.Center).Radius(17).Background(ui.RGBA(24, 31, 43, 0.94)).Border(1, ui.RGBA(255, 255, 255, 0.18)).
		Shadow(0, 4, 14, -3, colMenuShade).DragWindow().Children(func() {
		hint := "远程 · " + s.PeerName
		ui.Row(c).Grow(1).MinWidth(0).FillHeight().AlignItems(ui.Center).PaddingX(3).Gap(4).DragWindow().
			Label("拖动本地窗口").Tooltip(hint + " · 双击切换最大化").Children(func() {
			chromeIcon(c, appGripIcon, 14, colSessInk)
			if barWidth >= 296 {
				ui.Text(c, hint).MinWidth(0).Shrink(1).SingleLine().FontSize(12).TextColor(colWhite).PassThrough()
			}
		})
		button := func(label string, icon *ui.SVG, action func(), selected, danger bool) ui.Element {
			b := ui.ButtonBase(c.Key(label)).Size(26, 26).Shrink(0).Center().Radius(13).Label(label).Tooltip(label)
			if action != nil {
				b.OnClick(func() { s.ResetInput(); action() })
			}
			if selected {
				b.Background(colBlueD)
			}
			if b.Hovered() {
				if danger {
					b.Background(ui.RGB(0xD6, 0x36, 0x45))
				} else {
					b.Background(ui.RGBA(255, 255, 255, 0.2))
				}
			}
			b.Children(func() { chromeIcon(c, icon, 14, colWhite) })
			return b
		}
		button("窗口列表", appWindowIcon, v.Picker, false, false)
		button("完整桌面", iconMonitor, v.Desktop, false, false)
		pin := "置顶"
		if v.Pinned {
			pin = "取消置顶"
		}
		button(pin, sessPinIcon, v.TogglePin, v.Pinned, false)
		settings := button("窗口设置", iconSettings, nil, s.menuOpen, false)
		if v.localIME() {
			settings.Tooltip("窗口设置 · 本机输入法")
		} else {
			settings.Tooltip("窗口设置 · 物理键盘")
		}
		settings.PopoverMenuButton(func(m *ui.Menu) {
			if v.OnText != nil && m.Item("使用本机输入法").Checked(v.localIME()).Chosen() {
				s.ResetInput()
				v.physicalKeys = !v.physicalKeys
			}
			if m.Item("拖边同步远端尺寸").Checked(v.CanResize && !v.LocalScaleOnly).Disabled(!v.CanResize).Chosen() && v.CanResize {
				v.LocalScaleOnly = !v.LocalScaleOnly
			}
			m.Separator()
			s.scaleChoices(m)
		}, ui.PopoverMenuButtonOptions{At: ui.AnchorBottomEnd, Self: ui.AnchorTopEnd, Open: &s.menuOpen})
		if s.menuOpen {
			s.ResetInput()
		}
		ui.Box(c).Width(1).Height(14).Background(ui.RGBA(255, 255, 255, 0.22)).PassThrough()
		button("最小化", iconMin, s.Window.Minimize, false, false)
		label, icon := "最大化", iconMax
		if s.Window.IsMaximized != nil && s.Window.IsMaximized() {
			label, icon = "还原", iconRestore
		}
		button(label, icon, s.Window.ToggleMaximize, false, false)
		button("关闭本地窗口", iconClose, s.Window.Close, false, true)
	})
}
