package desktopui

import (
	"math"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// TerminalManagerTitleBarHeight is the custom title bar height in DIP.
const TerminalManagerTitleBarHeight = 48

// TerminalSession identifies a real controller-owned session. ID is opaque,
// independent of the visible name and the order of the cards.
type TerminalSession struct {
	ID, Name  string
	CreatedAt time.Time
	Ending    bool
	Ended     bool
}

// TerminalManager is a separate, borderless window. The controller decides
// when creation is available (including the negotiated session limit).
type TerminalManager struct {
	Window     WindowControls
	Snapshot   func()
	DeviceName string
	Connected  bool
	Status     string
	Sessions   []TerminalSession
	OnCreate   func()
	OnOpen     func(id string)
	OnRename   func(id, name string) // local alias, never a remote command
	OnEnd      func(id string)
	OnRemove   func(id string)
}

func (m *TerminalManager) View() {
	mount()
	if m.Snapshot != nil {
		ui.Watch(revision, func(_, _ uint64) { m.Snapshot() })
	}
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Font("Microsoft YaHei UI, Segoe UI"), s.Background(colWhite)).Children(func() {
		ui.Box().Style(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Width(s.Fill), s.Height(192),
			ui.GradientFill(ui.LinearGradient{From: s.RGB(245, 248, 255), To: colWhite, Angle: 180})).PassThrough(true)
		ui.Row().Style(s.Width(s.Fill), s.Height(TerminalManagerTitleBarHeight), s.NoShrink(true), s.Align(s.Stretch)).Children(func() {
			ui.Row().Style(s.Grow(1), s.Padding(0, 20), s.Align(s.Center)).DragWindow().Children(func() {
				ui.Text("终端远控").Style(s.FontSize(12), s.TextColor(colTxt)).PassThrough(true)
			})
			terminalWindowButton("最小化", iconMin, m.Window.Minimize, colSel)
			terminalWindowButton("关闭", iconClose, m.Window.Close, s.RGB(232, 17, 35))
		})
		ui.Row().Style(s.Width(s.Fill), s.Height(64), s.NoShrink(true), s.Padding(0, 20), s.Align(s.Center), s.Gap(12)).Children(func() {
			ui.Text(func() string { revision(); return m.DeviceName }).Style(s.FontSize(16), s.FontWeight(s.Bold), s.TextColor(colTxt), s.MinWidth(0), s.Shrink(1), s.SingleLine(true))
			ui.Row().Style(s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
				ui.Box().Style(s.Width(8), s.Height(8), s.Radius(4), s.Background(func() s.Color {
					revision()
					if m.Connected {
						return s.RGB(19, 211, 135)
					}
					return colTxt3
				}))
				ui.Text(func() string {
					revision()
					if m.Connected {
						return "已连接"
					}
					return "未连接"
				}).Style(s.FontSize(12), s.TextColor(colTxt2), s.NoWrap(true))
			})
			ui.Spacer()
			terminalManagerButton("创建新的终端会话", 152, 32, 14, func() bool { return !m.Connected || m.OnCreate == nil }, func() {
				if m.Connected && m.OnCreate != nil {
					m.OnCreate()
				}
			})
		})
		ui.Dynamic(func() {
			revision()
			if m.Status != "" && m.Status != "已连接" && m.Status != "未连接" {
				ui.Text(m.Status).Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(0, 20, 12, 20), s.FontSize(12), s.TextColor(colTxt2))
			}
		})
		ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(0, 20, 20, 20), s.Gap(10)).Children(func() {
				ui.Show(func() bool { revision(); return len(m.Sessions) == 0 }, func() {
					ui.Text("暂无终端会话").Style(s.Width(s.Fill), s.Padding(28, 0), s.FontSize(13), s.TextColor(colTxt3), s.TextAlign(s.Center))
				})
				ui.ForStore(func() []TerminalSession { revision(); return m.Sessions },
					func(session TerminalSession) string { return session.ID }, m.sessionCard)
			})
		})
	})
}

func terminalWindowButton(label string, icon *ui.SVG, fn func(), hover s.Color) {
	ui.ButtonBase().Label(label).Disabled(fn == nil).OnClick(fn).Style(
		s.Width(48), s.Height(TerminalManagerTitleBarHeight), s.NoShrink(true), s.Hover(s.Background(hover)),
	).Children(func() { chromeIcon(icon, 16, colTxt) })
}

func terminalManagerButton(label string, width, height, size float32, disabled func() bool, fn func()) {
	off := func() bool { revision(); return disabled() }
	ui.ButtonBase().Label(label).Disabled(off).OnClick(action(fn)).Style(
		s.Width(width), s.Height(height), s.NoShrink(true), s.Radius(4), s.Align(s.Center), s.Justify(s.Center),
		s.Background(colWhite), s.BorderWidth(1), s.BorderColor(s.RGB(224, 224, 224)),
		s.Shadow(s.BoxShadow{Y: 1, Color: s.RGBA(0, 0, 0, 0.22)}), s.Hover(s.Background(s.RGB(246, 248, 251))),
	).Children(func() {
		ui.Text(label).Style(s.NoWrap(true), s.FontSize(size), s.TextColor(func() s.Color {
			if off() {
				return colTxt3
			}
			return colTxt
		})).PassThrough(true)
	})
}

func (m *TerminalManager) sessionCard(item *ui.Store[TerminalSession]) {
	id := item.Peek().ID
	rename := ui.NewSignal(false)
	ui.Row().Style(s.Width(s.Fill), s.Height(64), s.NoShrink(true), s.Padding(0, 15), s.Align(s.Center), s.Gap(12),
		s.Background(colWhite), s.BorderWidth(1), s.BorderColor(s.RGB(225, 225, 225)), s.Radius(4)).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
			ui.Text(func() string { return item.Get().Name }).Style(s.FontSize(14), s.TextColor(colTxt), s.SingleLine(true))
			if created := item.Peek().CreatedAt; !created.IsZero() {
				ui.Text(created.Local().Format("2006-01-02 15:04")).Style(s.FontSize(12), s.TextColor(colTxt3), s.SingleLine(true))
			}
		})
		// End/exit may arrive while a menu is up. Rebuild the actions,
		// not the card or an in-progress rename, on that transition.
		ui.Dynamic(func() {
			session := item.Get()
			switch {
			case session.Ended:
				ui.Text("已结束").Style(s.FontSize(12), s.TextColor(colTxt3), s.NoWrap(true))
			case session.Ending:
				ui.Text("正在结束…").Style(s.FontSize(12), s.TextColor(colTxt3), s.NoWrap(true))
			default:
				terminalManagerButton("打开终端", 88, 24, 12, func() bool { return !m.Connected || m.OnOpen == nil }, func() {
					if m.Connected && m.OnOpen != nil {
						m.OnOpen(id)
					}
				})
			}
			more := ui.ButtonBase().Label("更多操作").Style(s.Width(32), s.Height(28), s.NoShrink(true), s.Radius(4), s.Hover(s.Background(colSel)))
			more.PopoverMenuButton(func(menu *ui.Menu) {
				menu.Item("重命名").Disabled(m.OnRename == nil).OnClick(func() { rename.Set(true) })
				if session.Ended {
					menu.Item("移除记录").Disabled(m.OnRemove == nil).OnClick(action(func() {
						if m.OnRemove != nil {
							m.OnRemove(id)
						}
					}))
				} else {
					menu.Item("结束会话").Disabled(!m.Connected || session.Ending || m.OnEnd == nil).OnClick(action(func() {
						if m.Connected && !session.Ending && m.OnEnd != nil {
							m.OnEnd(id)
						}
					}))
				}
			}, ui.PopoverMenuButtonOptions{Placement: ui.Placement{Align: s.End, Offset: 4}})
			more.Children(func() {
				ui.Row().Style(s.Gap(4)).PassThrough(true).Children(func() {
					for range 3 {
						ui.Box().Style(s.Width(2.5), s.Height(2.5), s.Radius(2), s.Background(colTxt)).PassThrough(true)
					}
				})
			})
		})
	})
	// Own the dialog with the keyed card, not the short-lived popup. A
	// refresh keeps its draft; removing the session dismisses the dialog.
	ui.DialogBase(rename, func(back, panel ui.Element) {
		name := ui.NewSignal(item.Peek().Name)
		disabled := func() bool { return strings.TrimSpace(name.Get()) == "" || m.OnRename == nil }
		save := func() {
			if disabled() {
				return
			}
			rename.Set(false)
			if alias := strings.TrimSpace(name.Peek()); alias != item.Peek().Name {
				m.OnRename(id, alias)
			}
		}
		back.Style(s.Background(s.RGBA(0, 0, 0, .28)))
		panel.Label("重命名会话").Style(s.Width(360), s.Padding(20), s.Gap(16), s.Radius(8), s.Background(colWhite))
		ui.Text("重命名会话").Style(s.FontSize(16), s.FontWeight(s.Bold), s.TextColor(colTxt))
		ui.TextInputBase(name).SetTextSelection(0, math.MaxInt).OnSubmit(action(save)).
			Label("会话名称").AutoFocus().Style(s.Width(s.Fill), s.Height(34), s.Padding(0, 10),
			s.BorderWidth(1), s.BorderColor(colLine), s.Focused(s.BorderColor(colBlueD)), s.Radius(4), s.FontSize(14), s.TextColor(colTxt))
		ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(10)).Children(func() {
			deviceDialogButton("取消", 72, 30, false, func() { rename.Set(false) })
			terminalManagerButton("确定", 72, 30, 13, disabled, save)
		})
	})
}
