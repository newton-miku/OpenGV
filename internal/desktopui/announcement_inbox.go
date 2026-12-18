package desktopui

import (
	"time"

	s "github.com/egoist/mygo/style"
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

func (a *App) announcementButton() ui.Element {
	b := &a.Inbox
	ready := ui.NewMemo(func() bool {
		revision()
		return b.OnRefresh != nil && a.pendingAssistance() == nil
	})
	btn := ui.ButtonBase().Key("inbox").Style(s.Width(48), s.Height(36), s.NoShrink(true), s.Radius(5),
		s.Hover(s.Background(colSel)), s.Focused(s.Background(colSel)),
		s.When(func() bool { revision(); return b.open }, s.Background(colSel))).
		Label("消息中心").Tooltip("消息中心").Disabled(func() bool { return !ready.Get() })
	btn.OnClick(action(func() {
		if b.open {
			b.close()
			return
		}
		a.closeSessionSwitcher()
		a.mainMenuOpen, a.deviceMenuOpen = false, false
		if b.OnRefresh == nil || a.pendingAssistance() != nil {
			return
		}
		b.open = true
		b.OnRefresh()
	}))
	btn.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(2)).PassThrough(true).Children(func() {
			chromeIcon(iconBell, 20, colTxt).Style(s.When(func() bool { return !ready.Get() }, s.TextColor(colTxt2)))
			ui.Show(func() bool {
				revision()
				now := time.Now()
				for _, n := range b.Items {
					if n.visible(now) && b.Read[n.ID] < n.Version {
						return true
					}
				}
				return false
			}, func() {
				ui.Box().Style(s.Width(7), s.Height(7), s.Radius(4), s.NoShrink(true), s.Background(colBlueD)).PassThrough(true)
			})
		})
	})
	return btn
}

func (a *App) announcementPopup(anchor ui.Element) {
	c := ui.Current()
	b := &a.Inbox
	open := boolSignal(&b.open)
	ui.Watch(open.Get, func(show, wasOpen bool) {
		if wasOpen && !show {
			b.close()
		}
	})
	ui.Watch(func() bool {
		revision()
		return b.open && a.pendingAssistance() != nil
	}, func(blocked, _ bool) {
		if blocked {
			b.close()
			open.Set(false)
		}
	})
	ui.PopoverBase(anchor, open, func(p ui.Element) {
		p.Label("公告消息面板").Style(s.Width(func() float32 { return min(390, max(1, c.Size().Get().Width-16)) }),
			s.Height(func() float32 { return min(420, max(1, c.Size().Get().Height-60)) }),
			s.Radius(8), s.BorderWidth(1), s.BorderColor(colLine), s.Background(colWhite),
			s.Shadow(s.BoxShadow{Y: 6, Blur: 20, Spread: -6, Color: colMenuShade}))
		appSection(b.announcementContents)
	})
}

func (b *AnnouncementInbox) announcementContents() {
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
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(14), s.Gap(8), s.Align(s.Stretch)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text("消息中心").Style(s.FontSize(16), s.FontWeight(s.Bold), s.TextColor(colTxt))
			ui.Spacer()
			deviceDialogButton("刷新公告", 76, 28, false, b.OnRefresh)
			deviceDialogButton("关闭", 52, 28, false, b.close)
		})
		if b.Status != "" {
			ui.Text(b.Status).Style(s.FontSize(12), s.TextColor(colTxt2))
		}
		if b.ReadStatus != "" {
			ui.Text(b.ReadStatus).Style(s.FontSize(12), s.TextColor(colTxt2))
		}
		if detail != nil {
			ui.Row().Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(8), s.Align(s.Center)).Children(func() {
				deviceDialogButton("返回列表", 76, 28, false, func() { b.selected, b.version = "", 0 })
				if b.Read[detail.ID] < detail.Version && b.ReadStatus != "" {
					deviceDialogButton("重试保存已读", 104, 28, false, func() { b.openItem(detail.ID, detail.Version) })
				}
			})
			ui.ScrollView().Key("body-"+detail.ID).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(0, 2, 0, 2), s.Gap(6), s.Align(s.Stretch)).Children(func() {
					ui.Text(detail.Title).Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(colTxt))
					ui.Text("发布于 "+detail.PublishedAt.Local().Format("2006-01-02 15:04")).Style(s.FontSize(11), s.TextColor(colTxt2))
					if !detail.ExpiresAt.IsZero() {
						ui.Text("到期于 "+detail.ExpiresAt.Local().Format("2006-01-02 15:04")).Style(s.FontSize(11), s.TextColor(colTxt2))
					}
					ui.Text(detail.Body).Style(s.FontSize(13), s.TextColor(colTxt))
				})
			})
			return
		}
		ui.Textf("公告 · %d 条未读", unread).Style(s.FontSize(12), s.TextColor(colTxt2))
		if len(items) == 0 {
			ui.Box().Style(s.Grow(1), s.MinHeight(0), s.Align(s.Center), s.Justify(s.Center)).Children(func() { ui.Text("暂无公告").Style(s.FontSize(13), s.TextColor(colTxt2)) })
			return
		}
		ui.ScrollView().Key("list").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(5), s.Align(s.Stretch)).Children(func() {
				for _, n := range items {
					rowButton := ui.ButtonBase().Key(n.ID).Style(s.Width(s.Fill), s.Height(48), s.NoShrink(true), s.Radius(5), s.Background(colField)).Label(n.Title).
						OnClick(action(func() { b.openItem(n.ID, n.Version) }))
					rowButton.Style(s.Hover(s.Background(colBluePale)), s.Focused(s.Background(colBluePale)))
					rowButton.Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(0, 9, 0, 9), s.Gap(8), s.Align(s.Center)).PassThrough(true).Children(func() {
							ui.Text(n.Title).Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.FontSize(13), s.TextColor(colTxt)).PassThrough(true)
							if b.Read[n.ID] < n.Version {
								ui.Text("未读").Style(s.NoShrink(true), s.FontSize(11), s.TextColor(colBlueD)).PassThrough(true)
							}
						})
					})
				}
			})
		})
	})
}
