package desktopui

import (
	"errors"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var errWindowEnded = errors.New("该会话窗口已结束")

// LANSessionWindow is one already-rendered local child. Show is bound to its
// original record, not an address lookup that could target a later session.
type LANSessionWindow struct {
	Address string
	Show    func() error
}

func (a *App) closeSessionSwitcher() {
	a.sessionsOpen, a.sessionsError = false, ""
}

func (a *App) openSessionSwitcher() {
	if a.pendingAssistance() != nil {
		return
	}
	a.mainMenuOpen, a.deviceMenuOpen, a.deviceInfoOpen = false, false, false
	a.closeMoreTools()
	a.sessionsError = ""
	// A receiver has a status page, not an outgoing desktop window. Its
	// local Stop button must remain accessible even from the collapsed view.
	if a.outboundBlocked() {
		a.sessionsOpen, a.assistExpanded = false, true
		return
	}
	a.sessionsOpen = true
}

type switcherRow struct {
	key, name, target, kind, action string
	icon                            *ui.SVG
	show                            func() error
}

func (a *App) switcherRows() []switcherRow {
	var rows []switcherRow
	if a.pendingAssistance() != nil || a.outboundBlocked() {
		return nil
	}
	v := &a.Account.Desktop
	if id, show, watch := v.OutgoingID, v.OnShow, v.OutgoingWatch; id != "" && show != nil && v.OutgoingPhase == DesktopStreaming {
		d, _ := a.accountDevice(id)
		kind, action, icon := "远程控制", "显示远控窗口", iconMonitor
		if watch {
			kind, action, icon = "只读观看", "显示观看窗口", iconWatch
		}
		rows = append(rows, switcherRow{
			key: "public:" + id, name: d.Name, target: id,
			kind: kind, action: action, icon: icon,
			show: func() error {
				if v.OutgoingID != id || v.OutgoingWatch != watch || v.OutgoingPhase != DesktopStreaming || v.OnShow == nil {
					return errWindowEnded
				}
				return show(id)
			},
		})
	}
	if a.LANSessionWindows != nil {
		for _, w := range a.LANSessionWindows() {
			if w.Address != "" && w.Show != nil {
				d, _ := a.deviceAt(w.Address)
				rows = append(rows, switcherRow{
					key: "lan:" + w.Address, name: d.Name, target: w.Address,
					kind: "局域网远控", action: "显示远控窗口", icon: iconMonitor, show: w.Show,
				})
			}
		}
	}
	return rows
}

func (a *App) recallSwitcherRow(r switcherRow) {
	if !a.sessionsOpen || a.pendingAssistance() != nil || a.outboundBlocked() || r.show == nil {
		return
	}
	if err := r.show(); err != nil {
		a.sessionsError = "显示窗口失败：" + err.Error()
		return
	}
	a.closeSessionSwitcher()
}

// The device page supplies the initial selection, not a change of navigation
// or a request to connect. Other pages start at the first available window.
func (a *App) switcherDeviceKey() string {
	if a.Nav == navDevice && a.selectedAccountID != "" {
		return "public:" + a.selectedAccountID
	}
	if (a.Nav == navDevice || a.Nav == navFiles) && a.selectedAccountID == "" {
		return "lan:" + a.selected.Addr
	}
	return ""
}

type switcherFocus struct {
	key   string
	index int
}

const (
	switcherRowHeight = 54
	switcherRowGap    = 4
	switcherStride    = switcherRowHeight + switcherRowGap
)

func (a *App) switcherList(panel ui.Element, prev *switcherFocus, rows []switcherRow, width, height float32) {
	at := prev.index
	buttons := make([]ui.Element, len(rows))
	// A press on the panel's padding shouldn't strand keyboard navigation.
	panel.OnClick(func() { buttons[prev.index].Focus() })
	list := ui.ScrollView().Key("list").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).FocusGroup(ui.Vertical)
	list.OnKey(func(key ui.KeyEvent) bool {
		if key.Mods != 0 || key.Key != ui.KeyPageUp && key.Key != ui.KeyPageDown {
			return false
		}
		step := max(1, int(height+switcherRowGap)/switcherStride)
		if key.Key == ui.KeyPageUp {
			step = -step
		}
		buttons[min(max(0, prev.index+step), len(rows)-1)].Focus()
		return true
	})
	list.Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(0, 6, 0, 0), s.Gap(switcherRowGap), s.Align(s.Stretch)).Children(func() {
			for i, r := range rows {
				b := ui.ButtonBase().Key(r.key).Style(s.Width(s.Fill), s.Height(switcherRowHeight), s.Padding(0, 10),
					s.Gap(8), s.Radius(5), s.Background(colSide), s.BorderWidth(1), s.BorderColor(colSide),
					s.Hover(s.Background(colSel), s.BorderColor(colSel)),
					s.Focused(s.Background(colBluePale), s.BorderColor(colBlue))).
					FocusRingColor(colBlue).FocusRingOffset(-2).OnClick(action(func() { a.recallSwitcherRow(r) }))
				buttons[i] = b
				visible := b.InView(ui.InViewOptions{Amount: .95})
				b.OnFocus(func(focused bool) {
					if focused {
						if prev.key != r.key && a.sessionsError != "" {
							a.sessionsError = ""
							Refresh()
						}
						*prev = switcherFocus{key: r.key, index: i}
					}
				}).OnKey(func(key ui.KeyEvent) bool {
					if key.Key != ui.KeyEnter && key.Key != ui.KeySpace {
						return false
					}
					if key.Repeat {
						return true
					}
					// Reveal an offscreen target before allowing activation.
					if key.Mods == 0 && !visible.Peek() {
						b.ScrollIntoView(ui.ScrollIntoViewOptions{})
						return true
					}
					return false
				})
				r.buttonContent(b, width)
			}
		})
	})
	buttons[at].AutoFocus()
}

// The theme tooltip can be wider than a narrow window. Constrain the
// native tooltip to the panel and only show it for elided text.
func switcherTooltip(anchor ui.Element, text string, width float32) {
	truncated := anchor.Truncated()
	ui.TooltipBase(anchor, func() string {
		if truncated.Get() {
			return text
		}
		return ""
	}, func(tip ui.Element) {
		tip.Style(s.MaxWidth(min(320, width)), s.Padding(5, 8), s.Radius(5), s.Background(colTxt)).Children(func() {
			ui.Text(text).Style(s.FontSize(12), s.TextColor(colWhite))
		})
	})
}

func (r switcherRow) buttonContent(b ui.Element, width float32) {
	name := strings.TrimSpace(r.name)
	identity := r.target
	if name == "" || name == r.target {
		name = r.target
	} else {
		identity = name + " · " + r.target
	}
	b.Label(r.action + "：" + identity).Description(r.kind).Children(func() {
		if width >= 280 {
			chromeIcon(r.icon, 20, colBlueD)
		}
		// Keep both ends of a machine name and give the unique ID/address
		// its own space. The full identity is available even when both elide.
		info := ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Align(s.Stretch), s.Gap(2))
		switcherTooltip(info, identity, width)
		info.Children(func() {
			ui.Text(name).Style(s.FontSize(13), s.TextColor(colTxt), s.SingleLine(true)).TruncateMiddle()
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Text(r.kind).Style(s.FontSize(11), s.TextColor(colTxt2), s.SingleLine(true), s.NoShrink(true))
				if name != r.target {
					ui.Text(r.target).Style(s.FontSize(11), s.TextColor(colTxt2), s.MinWidth(0), s.Shrink(1), s.SingleLine(true)).TruncateMiddle()
				}
			})
		})
		if width >= 356 {
			ui.Text(r.action).Style(s.FontSize(13), s.TextColor(colBlueD), s.NoWrap(true), s.NoShrink(true)).PassThrough(true)
		} else {
			chromeIcon(iconArrow, 16, colBlueD)
		}
	})
}

func (a *App) sessionSwitcher() {
	c := ui.Current()
	open := boolSignal(&a.sessionsOpen)
	ui.Watch(open.Get, func(on, _ bool) {
		if !on {
			a.closeSessionSwitcher()
		}
	})
	ui.Watch(revision, func(_, _ uint64) {
		if a.sessionsOpen && (a.pendingAssistance() != nil || a.outboundBlocked()) {
			a.closeSessionSwitcher()
			open.Set(false)
			Refresh()
		}
	})
	ui.DialogBase(open, func(back, panel ui.Element) {
		back.Style(s.Background(s.RGBA(0, 0, 0, .30)))
		// Escape also dismisses the dialog while a tooltip is showing.
		panel.Label("当前会话").Style(s.Radius(8), s.Overflow(s.Clip), s.Background(colWhite),
			s.Shadow(s.BoxShadow{Y: 10, Blur: 28, Color: s.RGBA(0, 0, 0, .20)})).
			OnShortcut(0, ui.KeyEscape, action(a.closeSessionSwitcher))
		prev := switcherFocus{key: a.switcherDeviceKey(), index: -1}
		roster := ui.NewMemoFunc(func() []switcherRow {
			revision()
			return a.switcherRows()
		}, func(a, b []switcherRow) bool {
			return slices.EqualFunc(a, b, func(x, y switcherRow) bool {
				return x.key == y.key && x.name == y.name && x.kind == y.kind
			})
		})
		ui.Dynamic(func() {
			rows := roster.Get()
			// Retain the selected window across reorders. Clear its error
			// before building the note if a neighbour replaces it.
			at := slices.IndexFunc(rows, func(r switcherRow) bool { return r.key == prev.key })
			if at < 0 {
				a.sessionsError = ""
				at = min(max(0, prev.index), len(rows)-1)
			}
			if at >= 0 {
				prev = switcherFocus{key: rows[at].key, index: at}
			}
			size := c.Size().Get()
			width, height := size.Width, size.Height
			pw := min(490, max(1, width-28))
			pad, gap := float32(16), float32(8)
			if pw < 380 {
				pad = 10
			}
			if height < 220 {
				pad, gap = 8, 4
			}
			// Reserve the same line for the note and any error, so a failed recall
			// does not push the focused row below the viewport.
			const titleH, noteH, footerH = 26, 18, 30
			fixed := 2*pad + 3*gap + titleH + noteH + footerH
			visibleRows := min(4, max(1, len(rows)))
			listH := min(float32(visibleRows*switcherStride-switcherRowGap), max(0, height-24-fixed))
			inner := max(1, pw-2*pad)
			panel.Style(s.Width(pw), s.Height(min(fixed+listH, max(1, height-24))))
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(pad), s.Align(s.Stretch), s.Gap(gap)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Height(titleH), s.NoShrink(true), s.Align(s.Center)).Children(func() {
					ui.Text("当前会话").Style(s.FontSize(18), s.FontWeight(s.Bold), s.TextColor(colTxt), s.SingleLine(true))
					if len(rows) > 1 {
						ui.Spacer()
						ui.Textf("%d 个窗口", len(rows)).Style(s.FontSize(12), s.TextColor(colTxt2), s.SingleLine(true))
					}
				})
				ui.Dynamic(func() {
					revision()
					if a.sessionsError != "" {
						note := ui.Text(a.sessionsError).Style(s.Height(noteH), s.NoShrink(true), s.FontSize(12), s.TextColor(colQualityError), s.SingleLine(true))
						switcherTooltip(note, a.sessionsError, inner)
					} else {
						ui.Text("切换窗口不会重新连接。").Style(s.Height(noteH), s.NoShrink(true), s.FontSize(12), s.TextColor(colTxt2), s.SingleLine(true))
					}
				})
				if len(rows) == 0 {
					ui.Box().Style(s.Grow(1), s.MinHeight(0), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
						ui.Text("暂无可切换的会话窗口").Style(s.FontSize(13), s.TextColor(colTxt2), s.SingleLine(true))
					})
				} else {
					a.switcherList(panel, &prev, rows, inner, listH)
				}
				ui.Row().Key("footer").Style(s.Width(s.Fill), s.Height(footerH), s.NoShrink(true), s.Align(s.Center), s.Gap(8)).Children(func() {
					if len(rows) > 0 {
						hint := "↑↓ 选择   Enter 显示   Esc 取消"
						if inner < 224 {
							hint = "↑↓ 选择   Enter 显示"
						}
						ui.Text(hint).Style(s.MinWidth(0), s.Shrink(1), s.SingleLine(true), s.FontSize(11), s.TextColor(colTxt2))
					}
					ui.Spacer()
					cancel := ui.ButtonBase().Key("close").Style(s.Width(64), s.Height(footerH), s.Radius(4), s.BorderWidth(1), s.BorderColor(colLine)).
						Label("关闭会话列表").FocusRingColor(colBlue).OnClick(action(a.closeSessionSwitcher)).
						Style(s.Hover(s.Background(colField)), s.Focused(s.Background(colField)))
					if len(rows) == 0 {
						panel.OnClick(func() { cancel.Focus() })
						cancel.AutoFocus()
					}
					cancel.Children(func() { ui.Text("取消").Style(s.FontSize(13), s.TextColor(colTxt)).PassThrough(true) })
				})
			})
		})
	})
}
