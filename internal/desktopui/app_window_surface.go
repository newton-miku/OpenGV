package desktopui

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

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

func (v *AppWindowView) View() {
	mount()
	s := &v.Surface
	c := ui.Current()
	c.Root().Style(style.Background(style.RGBA(0, 0, 0, 0)))
	// The floating toolbar never reserves space above the application.
	// Keep the native projection in sync with pointer and caret coordinates.
	type layout struct {
		size              ui.Size
		fit               ui.Fit
		dpi               float32
		native, connected bool
	}
	ui.Watch(func() layout {
		revision()
		return layout{c.Size().Get(), s.videoFit(), c.Scale().Get() * c.Zoom(), s.NativeVideo, s.hasFrame() && !s.Ended}
	}, func(v, _ layout) {
		if s.OnVideoLayout != nil {
			s.OnVideoLayout(0, v.fit, v.dpi)
		}
	})
	ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(func() style.Color {
		revision()
		if s.NativeVideo && s.hasFrame() && !s.Ended {
			return style.RGBA(0, 0, 0, 0)
		}
		return colSessCanvas
	})).Children(func() {
		canvas := ui.Box().Key("surface").Style(style.Width(style.Fill), style.Height(style.Fill), style.Align(style.Center), style.Justify(style.Center))
		canvas = s.inputCanvas(canvas, v)
		var edge ui.Element
		canvas.Children(func() {
			ui.Show(func() bool { revision(); return s.hasFrame() && !s.Ended }, func() {
				// The native presenter owns every live pixel. Only the static
				// sample uses a MyGo image, independent of the focused canvas.
				ui.Show(func() bool { revision(); return !s.NativeVideo }, func() {
					ui.DynamicOn(func() ui.Fit { revision(); return s.videoFit() }, func(fit ui.Fit) {
						ui.Image(func() ui.ImageSource { revision(); return s.Frame }).Fit(fit).
							Style(style.Width(style.Fill), style.Height(style.Fill)).PassThrough(true)
					})
				})
				type composition struct {
					text       string
					box, caret ui.Rect
				}
				ui.DynamicOn(func() composition {
					revision()
					if !s.inputArmed || s.appKeys.preedit == "" || !v.localIME() {
						return composition{}
					}
					box, caret := s.compositionBounds(c.Size().Get())
					return composition{s.appKeys.preedit, box, caret}
				}, func(mark composition) {
					if mark.text != "" {
						drawComposition(mark.text, mark.box, mark.caret)
					}
				})
				ui.Show(func() bool { revision(); return v.InputBlocked || s.appKeys.rejected }, func() {
					ui.Box().Style(style.Position(style.Absolute), style.Bottom(12), style.Align(style.Center),
						style.Justify(style.Center), style.Padding(7, 12), style.Radius(6), style.Background(colStatLayer)).
						PassThrough(true).Children(func() {
						ui.Text(func() string {
							revision()
							if v.InputBlocked {
								return "输入受阻，请将远端应用置前再单击"
							}
							return "文字未发送，请分段输入单行文字"
						}).Style(style.FontSize(12), style.TextColor(colWhite)).PassThrough(true)
					})
				})
			}, func() {
				ui.Text(func() string { revision(); return s.Status }).Style(style.FontSize(13), style.TextColor(colSessInk)).PassThrough(true)
			})
			edge = ui.Box().Key("app-edge").Style(style.Position(style.Absolute), style.Top(0))
		})
		v.capsule(edge)
	})
}

var appGripIcon = lineIcon(`<path d="M8 5h.1M16 5h.1M8 12h.1M16 12h.1M8 19h.1M16 19h.1" stroke-width="3"/>`)

func (v *AppWindowView) capsule(edge ui.Element) {
	const stripHeight, barHeight = 14, 34
	c, s := ui.Current(), &v.Surface
	near, over := ui.NewSignal(false), ui.NewSignal(false)
	visible := ui.NewMemo(func() bool {
		revision()
		return !s.hasFrame() || s.Ended || s.menuOpen || c.WindowActive().Get() && !s.mouse.held() && (near.Get() || over.Get())
	})
	ui.Watch(visible.Get, func(on, _ bool) { v.barVisible = on })
	width := func() float32 { return c.Size().Get().Width }
	barWidth := func() float32 { return min(float32(406), width()-16) }
	// The narrow reveal strip belongs to the remote surface. Expand it
	// behind the toolbar to keep the path to its buttons reachable.
	edge.OnHover(near.Set).Style(style.Dynamic(func() style.Attr {
		w, h := min(float32(96), width()/5), float32(stripHeight)
		if visible.Get() {
			w, h = barWidth()+16, stripHeight+barHeight+4
		}
		return style.Of(style.Left((width()-w)/2), style.Width(w), style.Height(h))
	}))
	menuOpen := boolSignal(&s.menuOpen)
	ui.Row().Key("app-controls").Cache().OnHover(over.Set).Hidden(func() bool { return !visible.Get() }).
		Style(style.Position(style.Absolute), style.Top(stripHeight), style.Left(func() float32 { return (width() - barWidth()) / 2 }),
			style.Width(barWidth), style.Height(barHeight), style.Padding(0, 5), style.Gap(2), style.Align(style.Center),
			style.Radius(17), style.Background(style.RGBA(24, 31, 43, 0.94)), style.BorderWidth(1),
			style.BorderColor(style.RGBA(255, 255, 255, 0.18)),
			style.Shadow(style.BoxShadow{Y: 4, Blur: 14, Spread: -3, Color: colMenuShade})).
		DragWindow().Children(func() {
		hint := func() string { revision(); return "远程 · " + s.PeerName }
		ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Height(style.Fill), style.Align(style.Center), style.Padding(0, 3), style.Gap(4)).
			DragWindow().Label("拖动本地窗口").Tooltip(func() string { return hint() + " · 双击切换最大化" }).Children(func() {
			chromeIcon(appGripIcon, 14, colSessInk)
			ui.Text(hint).Hidden(func() bool { return barWidth() < 296 }).
				Style(style.MinWidth(0), style.Shrink(1), style.SingleLine(true), style.FontSize(12), style.TextColor(colWhite)).PassThrough(true)
		})
		button := func(label string, icon *ui.SVG, callback func() func()) ui.Element {
			hover := style.RGBA(255, 255, 255, 0.2)
			if icon == iconClose {
				hover = style.RGB(0xD6, 0x36, 0x45)
			}
			b := ui.ButtonBase().Key(label).Style(style.Width(26), style.Height(26), style.NoShrink(true),
				style.Align(style.Center), style.Justify(style.Center), style.Radius(13), style.Hover(style.Background(hover))).
				Label(label).Tooltip(label)
			if callback != nil {
				b.OnClick(action(func() {
					s.ResetInput()
					if fn := callback(); fn != nil {
						fn()
					}
				}))
			}
			if icon != nil {
				b.Children(func() { chromeIcon(icon, 14, colWhite) })
			}
			return b
		}
		button("窗口列表", appWindowIcon, func() func() { return v.Picker })
		button("完整桌面", iconMonitor, func() func() { return v.Desktop })
		pin := func() string {
			revision()
			if v.Pinned {
				return "取消置顶"
			}
			return "置顶"
		}
		button("置顶", sessPinIcon, func() func() { return v.TogglePin }).Label(pin).Tooltip(pin).
			Style(style.When(func() bool { revision(); return v.Pinned }, style.Background(colBlueD)))
		settings := button("窗口设置", iconSettings, nil).Style(style.When(menuOpen, style.Background(colBlueD)))
		settings.Tooltip(func() string {
			revision()
			if v.localIME() {
				return "窗口设置 · 本机输入法"
			}
			return "窗口设置 · 物理键盘"
		})
		settings.PopoverMenuButton(func(m *ui.Menu) {
			if v.OnText != nil {
				m.Item("使用本机输入法").Checked(v.localIME()).OnClick(action(func() {
					s.ResetInput()
					v.physicalKeys = !v.physicalKeys
				}))
			}
			m.Item("拖边同步远端尺寸").Checked(v.CanResize && !v.LocalScaleOnly).Disabled(!v.CanResize).OnClick(action(func() {
				if v.CanResize {
					v.LocalScaleOnly = !v.LocalScaleOnly
				}
			}))
			m.Separator()
			s.scaleChoices(m)
		}, ui.PopoverMenuButtonOptions{Placement: ui.Placement{Align: style.End}, Open: menuOpen})
		ui.Box().Style(style.Width(1), style.Height(14), style.Background(style.RGBA(255, 255, 255, 0.22))).PassThrough(true)
		button("最小化", iconMin, func() func() { return s.Window.Minimize })
		maximized := func() bool { revision(); return s.Window.IsMaximized != nil && s.Window.IsMaximized() }
		name := func() string {
			if maximized() {
				return "还原"
			}
			return "最大化"
		}
		button("最大化", nil, func() func() { return s.Window.ToggleMaximize }).Label(name).Tooltip(name).Children(func() {
			ui.Show(maximized, func() { chromeIcon(iconRestore, 14, colWhite) }, func() { chromeIcon(iconMax, 14, colWhite) })
		})
		button("关闭本地窗口", iconClose, func() func() { return s.Window.Close })
	})
}
