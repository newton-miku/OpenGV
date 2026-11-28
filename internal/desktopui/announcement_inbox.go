package desktopui

import (
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"
)

// AnnouncementItem is a plain-text view, with a local deadline derived from
// the service clock. It carries neither an account nor a device identity.
type AnnouncementItem struct {
	ID, Title, Body                  string
	Version                          uint64
	PublishedAt, ExpiresAt, Deadline time.Time
}

// AnnouncementInbox is updated on the UI thread. Snapshots are immutable.
type AnnouncementInbox struct {
	Items              []AnnouncementItem
	Read               map[string]uint64
	Status, ReadStatus string
	OnRefresh          func()
	OnRead             func(string, uint64)
	open               bool
	selected           string
	version            uint64
}

func (n AnnouncementItem) visible(now time.Time) bool {
	return n.Deadline.IsZero() || now.Before(n.Deadline)
}

func (b *AnnouncementInbox) close() {
	b.open, b.selected, b.version = false, "", 0
}

func (b *AnnouncementInbox) openItem(id string, version uint64) {
	if !b.open {
		return
	}
	for _, n := range b.Items {
		if n.ID == id && n.Version == version && n.visible(time.Now()) {
			b.selected, b.version = id, version
			if b.OnRead != nil && b.Read[id] < version {
				b.OnRead(id, version)
			}
			return
		}
	}
}

func (a *App) announcementButton(c *ui.Context) ui.Element {
	b := &a.Inbox
	unread := 0
	now := time.Now()
	for _, n := range b.Items {
		if n.visible(now) && b.Read[n.ID] < n.Version {
			unread++
		}
	}
	ready := b.OnRefresh != nil && a.pendingAssistance() == nil
	btn := ui.ButtonBase(c).Size(48, 36).Shrink(0).Radius(5).Label("消息中心").Tooltip("消息中心").Disabled(!ready)
	fg := colTxt2
	if ready {
		fg = colTxt
		btn.OnClick(func() {
			if b.open {
				b.close()
				return
			}
			a.closeSessionSwitcher()
			a.mainMenuOpen, a.deviceMenuOpen = false, false
			b.open = true
			b.OnRefresh()
		})
		if btn.Hovered() || btn.Focused() || b.open {
			btn.Background(colSel)
		}
	}
	btn.Children(func() {
		ui.Row(c).Fill().Center().Gap(2).PassThrough().Children(func() {
			chromeIcon(c, iconBell, 20, fg)
			if unread > 0 {
				ui.Box(c).Size(7, 7).Radius(4).Shrink(0).Background(colBlueD).PassThrough()
			}
		})
	})
	return btn
}

func (a *App) announcementPopup(c *ui.Context, anchor ui.Element) {
	b := &a.Inbox
	if a.pendingAssistance() != nil {
		b.close()
	}
	if !b.open {
		return
	}
	now := time.Now()
	items := make([]AnnouncementItem, 0, len(b.Items))
	var detail *AnnouncementItem
	unread := 0
	for _, n := range b.Items {
		if !n.visible(now) {
			continue
		}
		items = append(items, n)
		if n.ID == b.selected && n.Version == b.version {
			detail = &n
		}
		if b.Read[n.ID] < n.Version {
			unread++
		}
	}
	if detail == nil {
		b.selected, b.version = "", 0
	}
	width, height := c.Size()
	p := ui.PopoverBase(c, anchor, &b.open, func(p ui.Element) {
		p.Label("公告消息面板").Size(min(390, max(1, width-16)), min(420, max(1, height-60))).
			Radius(8).Border(1, colLine).Background(colWhite).Shadow(0, 6, 20, -6, colMenuShade)
		ui.Column(c).Fill().Padding(14).Gap(8).AlignItems(ui.Stretch).Children(func() {
			ui.Row(c).FillWidth().Shrink(0).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "消息中心").FontSize(16).Bold().TextColor(colTxt)
				ui.Spacer(c)
				deviceDialogButton(c.Key("refresh"), "刷新公告", 76, 28, false, b.OnRefresh)
				deviceDialogButton(c.Key("close"), "关闭", 52, 28, false, b.close)
			})
			if b.Status != "" {
				ui.Text(c, b.Status).FontSize(12).TextColor(colTxt2)
			}
			if b.ReadStatus != "" {
				ui.Text(c, b.ReadStatus).FontSize(12).TextColor(colTxt2)
			}
			if detail != nil {
				ui.Row(c).FillWidth().Shrink(0).Gap(8).AlignItems(ui.Center).Children(func() {
					deviceDialogButton(c.Key("back"), "返回列表", 76, 28, false, func() { b.selected, b.version = "", 0 })
					if b.Read[detail.ID] < detail.Version && b.ReadStatus != "" {
						deviceDialogButton(c.Key("retry-read"), "重试保存已读", 104, 28, false, func() { b.openItem(detail.ID, detail.Version) })
					}
				})
				ui.Scroll(c.Key("body-" + detail.ID)).Grow(1).MinHeight(0).FillWidth().Children(func() {
					ui.Column(c).FillWidth().PaddingX(2).Gap(6).AlignItems(ui.Stretch).Children(func() {
						ui.Text(c, detail.Title).FontSize(15).Bold().TextColor(colTxt)
						ui.Text(c, "发布于 "+detail.PublishedAt.Local().Format("2006-01-02 15:04")).FontSize(11).TextColor(colTxt2)
						if !detail.ExpiresAt.IsZero() {
							ui.Text(c, "到期于 "+detail.ExpiresAt.Local().Format("2006-01-02 15:04")).FontSize(11).TextColor(colTxt2)
						}
						ui.Text(c, detail.Body).FontSize(13).TextColor(colTxt)
					})
				})
				return
			}
			ui.Text(c, fmt.Sprintf("公告 · %d 条未读", unread)).FontSize(12).TextColor(colTxt2)
			if len(items) == 0 {
				ui.Box(c).Grow(1).MinHeight(0).Center().Children(func() { ui.Text(c, "暂无公告").FontSize(13).TextColor(colTxt2) })
				return
			}
			ui.Scroll(c.Key("list")).Grow(1).MinHeight(0).FillWidth().Children(func() {
				ui.Column(c).FillWidth().Gap(5).AlignItems(ui.Stretch).Children(func() {
					for _, n := range items {
						row := c.Key(n.ID)
						rowButton := ui.ButtonBase(row).FillWidth().Height(48).Shrink(0).Radius(5).Label(n.Title).
							Background(colField).OnClick(func() { b.openItem(n.ID, n.Version) })
						if rowButton.Hovered() || rowButton.Focused() {
							rowButton.Background(colBluePale)
						}
						rowButton.Children(func() {
							ui.Row(row).Fill().PaddingX(9).Gap(8).AlignItems(ui.Center).PassThrough().Children(func() {
								ui.Text(row, n.Title).Grow(1).MinWidth(0).SingleLine().FontSize(13).TextColor(colTxt).PassThrough()
								if b.Read[n.ID] < n.Version {
									ui.Text(row, "未读").Shrink(0).FontSize(11).TextColor(colBlueD).PassThrough()
								}
							})
						})
					}
				})
			})
		})
	})
	if p.Valid() && p.Dismissed() {
		b.close()
	}
}
