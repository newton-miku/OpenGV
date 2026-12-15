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
	ui.Box(c).Fill().Background(colSessCanvas).Children(func() {
		canvas := ui.Box(c.Key("surface")).Fill().Center()
		canvas = s.inputCanvas(c, canvas, v)
		_, held := canvas.PressedButton()
		var box, caret ui.Rect
		if s.inputArmed && v.localIME() {
			box, caret = s.compositionBounds(c)
			canvas.InputMethod(true).TextCaret(caret)
		}
		var edge ui.Element
		canvas.Children(func() {
			if s.Frame == nil {
				ui.Text(c, s.Status).FontSize(13).TextColor(colSessInk).PassThrough()
				return
			}
			edge = v.video(c, canvas, held)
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
		v.capsule(c.Key("app-controls"), edge, held)
	})
}

// video returns the passive strip under the local controls. The canvas owns
// all input; its children only supply hover transitions and the cursor.
func (v *AppWindowView) video(c *ui.Context, canvas ui.Element, held bool) ui.Element {
	s := &v.Surface
	frame := ui.Image(c, s.Frame).Fill().Fit(s.videoFit())
	edge := ui.Box(c.Key("app-edge")).Absolute().Top(0)
	if !s.inputArmed || v.InputBlocked || s.appKeys.shape == ui.CursorDefault {
		frame.PassThrough()
		return edge
	}

	// Project once per layout, not a second time for every forwarded move.
	// The image and strip both use window coordinates in HitTest.
	width, height := c.Size()
	sx, sy := s.videoScales(width, height)
	w, h := float32(s.FrameWidth)*sx, float32(s.FrameHeight)*sy
	video := ui.Rect{X: (width - w) / 2, Y: (height - h) / 2, W: w, H: h}
	if held {
		// MyGo freezes hover during capture. Only a drag needs live
		// coordinates to drop the remote cursor in the letterbox.
		frame.PassThrough()
		x, y, over := canvas.PointerPosition()
		if over && video.Contains(x, y) {
			canvas.Cursor(s.appKeys.shape)
		}
		return edge
	}
	// No letterbox: the canvas cursor applies to the entire strip too.
	if w >= width && h >= height {
		frame.PassThrough()
		canvas.Cursor(s.appKeys.shape)
		return edge
	}
	inside := func(x, y float32, _ ui.Rect) bool { return video.Contains(x, y) }
	frame.Cursor(s.appKeys.shape).HitTest(inside)
	edge.Children(func() { ui.Box(c).Fill().Cursor(s.appKeys.shape).HitTest(inside) })
	return edge
}

var appGripIcon = lineIcon(`<path d="M8 5h.1M16 5h.1M8 12h.1M16 12h.1M8 19h.1M16 19h.1" stroke-width="3"/>`)

func (v *AppWindowView) capsule(c *ui.Context, edge ui.Element, held bool) {
	const stripHeight, barHeight = 14, 34
	s := &v.Surface
	width, _ := c.Size()
	bar := ui.Row(c).Absolute()
	// The passive edge belongs to the canvas; the local controls do not.
	// Watch both hover transitions, including when the bar covers the edge.
	near, over := edge.Hovered(), bar.Hovered()
	v.barVisible = s.Frame == nil || s.menuOpen || c.WindowActive() && !held && (near || over)
	if !v.barVisible {
		// Leave most remote tabs and menus alone, but stay reachable just
		// below the native window's resize border.
		hot := min(float32(96), width/5)
		edge.Left((width-hot)/2).Size(hot, stripHeight)
		bar.Hidden(true)
		return
	}
	barWidth := min(float32(406), width-16)
	edge.Left((width-barWidth)/2-8).Size(barWidth+16, stripHeight+barHeight+4)
	// Open below the trigger, never putting a button under the pointer
	// that revealed it. Cache the small local overlay, not the video.
	bar.Cache().Top(stripHeight).Left((width-barWidth)/2).Width(barWidth).Height(barHeight).PaddingX(5).Gap(2).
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
