package desktopui

import (
	"errors"
	"fmt"
	"slices"
	"strings"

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
	key    string
	index  int
	height float32
}

const (
	switcherRowHeight = 54
	switcherRowGap    = 4
	switcherStride    = switcherRowHeight + switcherRowGap
)

func (prev switcherFocus) focusIndex(panel, list ui.Element, rows []switcherRow, height float32) int {
	at := slices.IndexFunc(rows, func(r switcherRow) bool { return r.key == prev.key })
	page := max(1, int(height+switcherRowGap)/switcherStride)
	down, up := list.Shortcut(0, ui.KeyPageDown), list.Shortcut(0, ui.KeyPageUp)
	switch {
	case prev.index < 0 || panel.Focused():
		// Also restore the choice after a click in the dialog's padding.
		return max(0, at)
	case prev.key != "" && at < 0:
		// The focused window ended. Prefer its neighbour, not a stale callback.
		return min(prev.index, len(rows)-1)
	case down:
		return min(at+page, len(rows)-1)
	case up:
		return max(0, at-page)
	}
	return -1 // Leave native focus alone, including Tab to the footer.
}

func (a *App) switcherList(c *ui.Context, panel ui.Element, rows []switcherRow, width, height float32) {
	// One Tab stop for the list. MyGo moves focus (not activation) with
	// Up/Down and Home/End, and returns to the same button from the footer.
	list := ui.Scroll(c.Key("list")).Grow(1).MinHeight(0).FillWidth().FocusGroup(ui.Vertical)
	prev := ui.Local(list, "focus", func() switcherFocus {
		return switcherFocus{key: a.switcherDeviceKey(), index: -1}
	})
	focusAt := prev.focusIndex(panel, list, rows, height)
	var current switcherFocus
	list.Children(func() {
		ui.Column(c).FillWidth().PaddingRight(6).Gap(switcherRowGap).AlignItems(ui.Stretch).Children(func() {
			for i, r := range rows {
				b := ui.ButtonBase(c.Key(r.key)).FillWidth().Height(switcherRowHeight).PaddingX(10).Gap(8).Radius(5).
					Background(colSide).Border(1, colSide).
					FocusRingColor(colBlue).FocusRingOffset(-2).OnClick(func() { a.recallSwitcherRow(r) })
				if i == focusAt {
					b.Focus().ScrollIntoView()
				}
				if b.Focused() {
					current = switcherFocus{r.key, i, height}
					// A reorder or resize can hide a button without changing focus.
					// Do not pin it on every frame: the wheel must still work.
					if prev.key == r.key && current != *prev {
						b.ScrollIntoView()
					}
					// A manual scroll may have hidden the target. First bring it
					// back for confirmation instead of activating an unseen window.
					if !b.InViewAmount(.95) && (b.Shortcut(0, ui.KeyEnter) || b.Shortcut(0, ui.KeySpace)) {
						b.ScrollIntoView()
					}
					// Holding Enter on the title button must not immediately
					// recall a window or keep retrying a failed recall.
					b.HandleInput(func(ev ui.InputEvent) bool {
						return ev.Kind == ui.InputKeyDown && ev.Key == ui.KeyEnter && ev.Repeat
					})
					b.Background(colBluePale).BorderColor(colBlue)
				} else if b.Hovered() {
					b.Background(colSel).BorderColor(colSel)
				}
				r.buttonContent(c, b, width)
			}
		})
	})
	if prev.index >= 0 && prev.key != current.key {
		a.sessionsError = ""
	}
	*prev = current
}

// The theme tooltip can be wider than a narrow window. Constrain the
// native tooltip to the panel and only show it for elided text.
func switcherTooltip(c *ui.Context, anchor ui.Element, text string, width float32) {
	if !anchor.Truncated() {
		return
	}
	ui.TooltipBase(c, anchor, func(tip ui.Element) {
		tip.MaxWidth(min(320, width)).Padding(5, 8).Radius(5).Background(colTxt).Children(func() {
			ui.Text(c, text).FontSize(12).TextColor(colWhite)
		})
	})
}

func (r switcherRow) buttonContent(c *ui.Context, b ui.Element, width float32) {
	name := strings.TrimSpace(r.name)
	identity := r.target
	if name == "" || name == r.target {
		name = r.target
	} else {
		identity = name + " · " + r.target
	}
	b.Label(r.action + "：" + identity).Description(r.kind).Children(func() {
		if width >= 280 {
			chromeIcon(c, r.icon, 20, colBlueD)
		}
		// Keep both ends of a machine name and give the unique ID/address
		// its own space. The full identity is available even when both elide.
		info := ui.Column(c).Grow(1).Basis(0).MinWidth(0).AlignItems(ui.Stretch).Gap(2)
		switcherTooltip(c, info, identity, width)
		info.Children(func() {
			ui.Text(c, name).FontSize(13).TextColor(colTxt).SingleLine().TruncateMiddle()
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Text(c, r.kind).FontSize(11).TextColor(colTxt2).SingleLine().Shrink(0)
				if name != r.target {
					ui.Text(c, r.target).FontSize(11).TextColor(colTxt2).MinWidth(0).Shrink(1).SingleLine().TruncateMiddle()
				}
			})
		})
		if width >= 356 {
			ui.Text(c, r.action).FontSize(13).TextColor(colBlueD).NoWrap().Shrink(0).PassThrough()
		} else {
			chromeIcon(c, iconArrow, 16, colBlueD)
		}
	})
}

func (a *App) sessionSwitcher(c *ui.Context) {
	if !a.sessionsOpen {
		return
	}
	if a.pendingAssistance() != nil || a.outboundBlocked() {
		a.closeSessionSwitcher()
		return
	}
	rows := a.switcherRows()
	if len(rows) == 0 {
		a.sessionsError = ""
	}
	width, height := c.Size()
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
	panel := ui.DialogBase(c, &a.sessionsOpen, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, .30))
		panel.TabStop(false).Label("当前会话").Size(pw, min(fixed+listH, max(1, height-24))).
			Radius(8).Clip().Background(colWhite).Shadow(0, 10, 28, 0, ui.RGBA(0, 0, 0, .20))
		ui.Column(c).Fill().Padding(pad).AlignItems(ui.Stretch).Gap(gap).Children(func() {
			ui.Row(c).FillWidth().Height(titleH).Shrink(0).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "当前会话").FontSize(18).Bold().TextColor(colTxt).SingleLine()
				if len(rows) > 1 {
					ui.Spacer(c)
					ui.Text(c, fmt.Sprintf("%d 个窗口", len(rows))).FontSize(12).TextColor(colTxt2).SingleLine()
				}
			})
			if a.sessionsError != "" {
				note := ui.Text(c, a.sessionsError).Height(noteH).Shrink(0).FontSize(12).TextColor(colQualityError).SingleLine()
				switcherTooltip(c, note, a.sessionsError, inner)
			} else {
				ui.Text(c, "切换窗口不会重新连接。").Height(noteH).Shrink(0).FontSize(12).TextColor(colTxt2).SingleLine()
			}
			if len(rows) == 0 {
				ui.Box(c).Grow(1).MinHeight(0).Center().Children(func() {
					ui.Text(c, "暂无可切换的会话窗口").FontSize(13).TextColor(colTxt2).SingleLine()
				})
			} else {
				a.switcherList(c, panel, rows, inner, listH)
			}
			ui.Row(c.Key("footer")).FillWidth().Height(footerH).Shrink(0).AlignItems(ui.Center).Gap(8).Children(func() {
				if len(rows) > 0 {
					hint := "↑↓ 选择   Enter 显示   Esc 取消"
					if inner < 224 {
						hint = "↑↓ 选择   Enter 显示"
					}
					ui.Text(c, hint).MinWidth(0).Shrink(1).SingleLine().FontSize(11).TextColor(colTxt2)
				}
				ui.Spacer(c)
				cancel := ui.ButtonBase(c.Key("close")).Size(64, footerH).Radius(4).Border(1, colLine).
					Label("关闭会话列表").FocusRingColor(colBlue).OnClick(a.closeSessionSwitcher)
				if len(rows) == 0 {
					cancel.Focus()
				}
				if cancel.Hovered() || cancel.Focused() {
					cancel.Background(colField)
				}
				cancel.Children(func() { ui.Text(c, "取消").FontSize(13).TextColor(colTxt).PassThrough() })
			})
		})
	})
	// Escape must dismiss the dialog even when a long name's tooltip is up.
	if panel.Valid() && (panel.Dismissed() || panel.Shortcut(0, ui.KeyEscape)) {
		a.closeSessionSwitcher()
	}
}
