package desktopui

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"opengv/internal/proto"
)

var appWindowIcon = lineIcon(`<rect x="3" y="7" width="14" height="14" rx="2"/><path d="M7 7V5a2 2 0 0 1 2-2h10a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2h-2M3 11h14"/>`)

// AppWindowPreview shares the current decoded bitmap, not a second capture.
// A generation-qualified close can never target a reopened window.
type AppWindowPreview struct {
	proto.WindowStream
	Title, Status string
	Frame         ui.ImageSource
}

// AppWindowPicker is attached to an existing desktop, not a new connection.
type AppWindowPicker struct {
	Peer, Search, Notice string
	Loading, Denied      bool
	Windows              []proto.AppWindow
	Opened               []AppWindowPreview // opening order, independent of catalog refresh
	Activate, Close      func(proto.WindowStream)
	Tiled                bool
	ToggleLayout         func()
	Refresh, Desktop     func()
	Open                 func(proto.AppWindow)
}

func (p *AppWindowPicker) View(c *ui.Context) {
	query := strings.ToLower(strings.TrimSpace(p.Search))
	ui.Column(c).Fill().AlignItems(ui.Stretch).Background(colPage).Children(func() {
		ui.Column(c).FillWidth().Padding(18, 20, 14, 20).Gap(12).Background(colWhite).Children(func() {
			ui.Row(c).FillWidth().Gap(9).AlignItems(ui.Center).Children(func() {
				chromeIcon(c, appWindowIcon, 22, colBlueD)
				ui.Text(c, "独立窗口").FontSize(18).Bold().TextColor(colTxt).Shrink(0)
				ui.Text(c, p.Peer).Grow(1).MinWidth(0).SingleLine().TextColor(colTxt2).FontSize(12)
				deviceDialogButton(c.Key("desktop"), "完整桌面", 84, 30, false, p.Desktop)
			})
			if len(p.Opened) != 0 {
				p.previews(c.Key("open-windows"))
			}
			ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
				ui.TextInputBase(c.Key("window-search"), &p.Search).Grow(1).MinWidth(0).Height(34).PaddingX(12).Radius(6).Background(colField).Label("搜索窗口").Placeholder("搜索远端窗口标题").FontSize(13).TextColor(colTxt)
				if !p.Loading && !p.Denied {
					deviceDialogButton(c.Key("refresh"), "刷新", 66, 32, false, p.Refresh)
				}
			})
		})
		ui.Row(c).FillWidth().Padding(12, 20).AlignItems(ui.Center).Children(func() {
			ui.Text(c, fmt.Sprintf("正在运行 · %d", len(p.Windows))).FontSize(12).TextColor(colTxt2)
			ui.Spacer(c)
			if query != "" {
				ui.Text(c, "按标题筛选").FontSize(12).TextColor(colTxt2)
			} else if len(p.Opened) == 0 {
				ui.Text(c, fmt.Sprintf("最多可打开 %d 个", proto.MaxAppWindows)).FontSize(12).TextColor(colTxt2)
			}
		})
		ui.Scroll(c.Key("catalog")).FillWidth().Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Padding(0, 16, 12, 16).Gap(6).AlignItems(ui.Stretch).Children(func() {
				found := false
				for _, w := range p.Windows {
					if !strings.Contains(strings.ToLower(w.Title), query) {
						continue
					}
					found = true
					p.row(c.Key(fmt.Sprint(w.ID)), w)
				}
				if !found {
					title, hint := "暂无可用窗口", "请在被控端打开应用后刷新"
					switch {
					case p.Loading:
						title, hint = "正在获取窗口列表…", "等待被控端在 OpenGV 中确认，期间暂停远程输入"
					case p.Denied:
						title, hint = "未获得窗口共享许可", "完整桌面仍可使用。重新连接后可再次申请。"
					case query != "":
						title, hint = "没有匹配的窗口", "换个关键词，或刷新窗口列表"
					}
					ui.Column(c).FillWidth().Height(164).Center().Gap(9).Children(func() {
						chromeIcon(c, appWindowIcon, 32, colBlueD)
						ui.Text(c, title).FontSize(15).Bold().TextColor(colTxt)
						ui.Text(c, hint).FontSize(12).TextColor(colTxt2)
					})
				}
			})
		})
		hint := p.Notice
		if hint == "" {
			hint = "鼠标移到窗口顶部中央可显示控制条。完整桌面仍在共享。"
		}
		ui.Row(c).FillWidth().Padding(12, 18).Background(colWhite).Children(func() {
			ui.Text(c, hint).FillWidth().FontSize(12).TextColor(colTxt2)
		})
	})
}

func (p *AppWindowPicker) row(c *ui.Context, w proto.AppWindow) {
	active := false
	for _, opened := range p.Opened {
		if opened.ID == w.ID {
			active = true
			break
		}
	}
	desc := fmt.Sprintf("%d × %d", w.Width, w.Height)
	if w.Minimized {
		desc = "已最小化 · 远端还原后可用"
	} else if active {
		desc += "  ·  已在本机打开"
	}
	ui.Row(c).FillWidth().Height(64).PaddingX(14).AlignItems(ui.Center).Gap(12).Radius(7).Background(colWhite).Children(func() {
		ui.Box(c).Size(34, 34).Radius(7).Center().Background(colBluePale).Children(func() { chromeIcon(c, appWindowIcon, 19, colBlueD) })
		ui.Column(c).Grow(1).MinWidth(0).Gap(4).AlignItems(ui.Stretch).Children(func() {
			ui.Text(c, w.Title).SingleLine().FontSize(13).TextColor(colTxt).Tooltip(w.Title)
			ui.Text(c, desc).SingleLine().FontSize(11).TextColor(colTxt2)
		})
		label := "独立打开"
		if active {
			label = "切回窗口"
		}
		if !active && (w.Minimized || len(p.Opened) >= proto.MaxAppWindows) {
			reason := "已达上限"
			if w.Minimized {
				reason = "等待还原"
			}
			ui.Text(c, reason).FontSize(12).TextColor(colTxt2)
		} else {
			deviceDialogButton(c.Key("open"), label, 84, 30, !active, func() { p.Open(w) })
		}
	})
}

// Show only windows the user already opened. No preview pulls or host-side
// thumbnails are needed, even when filtering or refreshing the catalog.
func (p *AppWindowPicker) previews(c *ui.Context) {
	ui.Row(c).Height(26).FillWidth().AlignItems(ui.Center).Children(func() {
		ui.Text(c, fmt.Sprintf("已打开 %d / %d", len(p.Opened), proto.MaxAppWindows)).FontSize(12).Bold().TextColor(colTxt)
		ui.Spacer(c)
		if len(p.Opened) > 1 && p.ToggleLayout != nil {
			label := "平铺窗口"
			if p.Tiled {
				label = "还原布局"
			}
			deviceDialogButton(c.Key("layout"), label, 82, 26, false, p.ToggleLayout)
		}
	})
	ui.Row(c).FillWidth().Height(102).Gap(8).AlignItems(ui.Stretch).Children(func() {
		for _, item := range p.Opened {
			key := item.WindowStream
			ui.Column(c.Key(key.Stream)).Grow(1).Basis(0).MinWidth(0).Radius(7).Border(1, colLine).Background(colPage).Padding(4).AlignItems(ui.Stretch).Children(func() {
				bg := ui.RGB(0xE4, 0xEA, 0xF3)
				if item.Frame == nil {
					bg = colSessCanvas
				}
				b := ui.ButtonBase(c.Key("activate")).FillWidth().Height(66).Radius(5).Center().Background(bg).
					Label("切回 " + item.Title).Tooltip(item.Title).OnClick(func() {
					if p.Activate != nil {
						p.Activate(key)
					}
				})
				if b.Hovered() {
					b.Border(2, colBlueD)
				}
				b.Children(func() {
					if item.Frame != nil {
						ui.Image(c, item.Frame).Fill().Fit(ui.Contain).PassThrough()
					} else {
						ui.Text(c, item.Status).FontSize(11).TextColor(colSessInk).SingleLine().PassThrough()
					}
				})
				ui.Row(c).Height(26).FillWidth().PaddingX(3).Gap(4).AlignItems(ui.Center).Children(func() {
					ui.Text(c, item.Title).FontSize(11).TextColor(colTxt).Grow(1).MinWidth(0).SingleLine().Tooltip(item.Title)
					if p.Close != nil {
						iconButton(c.Key("close"), "关闭本地窗口 "+item.Title, iconClose, 20, 20, 12, false, func() { p.Close(key) })
					}
				})
			})
		}
	})
}
