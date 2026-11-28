package desktopui

import (
	"errors"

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
	key, target, kind, action string
	icon                      *ui.SVG
	show                      func() error
}

func (a *App) switcherRows() []switcherRow {
	var rows []switcherRow
	if a.pendingAssistance() != nil || a.outboundBlocked() {
		return nil
	}
	v := &a.Account.Desktop
	if id, show, watch := v.OutgoingID, v.OnShow, v.OutgoingWatch; id != "" && show != nil && v.OutgoingPhase == DesktopStreaming {
		target := id
		if d, ok := a.accountDevice(id); ok && d.Name != "" {
			target = d.Name + " · " + id
		}
		kind, action, icon := "远程控制", "显示远控窗口", iconMonitor
		if watch {
			kind, action, icon = "只读观看", "显示观看窗口", iconWatch
		}
		rows = append(rows, switcherRow{"public:" + id, target, kind, action, icon, func() error {
			if v.OutgoingID != id || v.OutgoingWatch != watch || v.OutgoingPhase != DesktopStreaming || v.OnShow == nil {
				return errWindowEnded
			}
			return show(id)
		}})
	}
	if a.LANSessionWindows != nil {
		for _, w := range a.LANSessionWindows() {
			if w.Address != "" && w.Show != nil {
				rows = append(rows, switcherRow{"lan:" + w.Address, w.Address, "局域网远控", "显示远控窗口", iconMonitor, w.Show})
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

func (a *App) sessionSwitcher(c *ui.Context) {
	if !a.sessionsOpen {
		return
	}
	if a.pendingAssistance() != nil || a.outboundBlocked() {
		a.closeSessionSwitcher()
		return
	}
	rows := a.switcherRows()
	width, height := c.Size()
	panelHeight := float32(158) + 59*float32(min(4, max(1, len(rows))))
	panel := ui.DialogBase(c, &a.sessionsOpen, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, .30))
		panel.Label("当前会话").Size(min(490, max(1, width-28)), min(panelHeight, max(1, height-24))).Radius(8).Background(colWhite).Shadow(0, 10, 28, 0, ui.RGBA(0, 0, 0, .20))
		ui.Column(c).Fill().Padding(18).AlignItems(ui.Stretch).Gap(8).Children(func() {
			ui.Text(c, "当前会话").FontSize(18).Bold().TextColor(colTxt)
			ui.Text(c, "选择已打开的窗口，返回时不会重新连接。").FontSize(12).TextColor(colTxt2)
			if len(rows) == 0 {
				ui.Box(c).Grow(1).MinHeight(0).Center().Children(func() { ui.Text(c, "暂无可切换的会话窗口").FontSize(13).TextColor(colTxt2) })
			} else {
				ui.Scroll(c.Key("list")).Grow(1).MinHeight(0).FillWidth().Children(func() {
					ui.Column(c).FillWidth().Gap(4).AlignItems(ui.Stretch).Children(func() {
						for _, r := range rows {
							row := c.Key(r.key)
							ui.Row(row).FillWidth().Height(54).PaddingX(10).AlignItems(ui.Center).Gap(8).Background(colSide).Radius(5).Children(func() {
								chromeIcon(row, r.icon, 20, colBlueD)
								ui.Column(row).Grow(1).MinWidth(0).AlignItems(ui.Stretch).Children(func() {
									ui.Text(row, r.target).SingleLine().FontSize(13).TextColor(colTxt)
									ui.Text(row, r.kind).SingleLine().FontSize(11).TextColor(colTxt2)
								})
								deviceDialogButton(row.Key("show"), r.action, 102, 30, false, func() { a.recallSwitcherRow(r) })
							})
						}
					})
				})
			}
			if a.sessionsError != "" {
				ui.Text(c, a.sessionsError).FontSize(12).TextColor(colTxt).SingleLine().Tooltip(a.sessionsError)
			}
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				ui.Spacer(c)
				deviceDialogButton(c.Key("close"), "关闭会话列表", 100, 30, false, a.closeSessionSwitcher)
			})
		})
	})
	if panel.Valid() && panel.Dismissed() {
		a.closeSessionSwitcher()
	}
}
