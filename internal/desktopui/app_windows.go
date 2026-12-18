package desktopui

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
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

func (p *AppWindowPicker) View() {
	mount()
	search := editSignal(&p.Search)
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch), s.Background(colPage)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(18, 20, 14, 20), s.Gap(12), s.Background(colWhite)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(9), s.Align(s.Center)).Children(func() {
				chromeIcon(appWindowIcon, 22, colBlueD)
				ui.Text("独立窗口").Style(s.FontSize(18), s.FontWeight(s.Bold), s.TextColor(colTxt), s.NoShrink(true))
				ui.Text(p.Peer).Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.TextColor(colTxt2), s.FontSize(12))
				deviceDialogButton("完整桌面", 84, 30, false, p.Desktop)
			})
			ui.Dynamic(func() {
				revision()
				if len(p.Opened) != 0 {
					p.previews()
				}
			})
			ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
				ui.TextInputBase(search).Placeholder("搜索远端窗口标题").Key("window-search").Style(s.Grow(1), s.MinWidth(0), s.Height(34), s.Padding(0, 12, 0, 12), s.Radius(6), s.Background(colField), s.FontSize(13), s.TextColor(colTxt)).Label("搜索窗口")
				ui.Dynamic(func() {
					revision()
					if !p.Loading && !p.Denied {
						deviceDialogButton("刷新", 66, 32, false, p.Refresh)
					}
				})
			})
		})
		ui.Dynamic(func() {
			revision()
			query := strings.ToLower(strings.TrimSpace(search.Get()))
			ui.Row().Style(s.Width(s.Fill), s.Padding(12, 20), s.Align(s.Center)).Children(func() {
				ui.Textf("正在运行 · %d", len(p.Windows)).Style(s.FontSize(12), s.TextColor(colTxt2))
				ui.Spacer()
				if query != "" {
					ui.Text("按标题筛选").Style(s.FontSize(12), s.TextColor(colTxt2))
				} else if len(p.Opened) == 0 {
					ui.Textf("最多可打开 %d 个", proto.MaxAppWindows).Style(s.FontSize(12), s.TextColor(colTxt2))
				}
			})
			ui.ScrollView().Key("catalog").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(0, 16, 12, 16), s.Gap(6), s.Align(s.Stretch)).Children(func() {
					found := false
					for _, w := range p.Windows {
						if !strings.Contains(strings.ToLower(w.Title), query) {
							continue
						}
						found = true
						p.row(w)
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
						ui.Column().Style(s.Width(s.Fill), s.Height(164), s.Align(s.Center), s.Justify(s.Center), s.Gap(9)).Children(func() {
							chromeIcon(appWindowIcon, 32, colBlueD)
							ui.Text(title).Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(colTxt))
							ui.Text(hint).Style(s.FontSize(12), s.TextColor(colTxt2))
						})
					}
				})
			})
			hint := p.Notice
			if hint == "" {
				hint = "鼠标移到窗口顶部中央可显示控制条。完整桌面仍在共享。"
			}
			ui.Row().Style(s.Width(s.Fill), s.Padding(12, 18), s.Background(colWhite)).Children(func() {
				ui.Text(hint).Style(s.Width(s.Fill), s.FontSize(12), s.TextColor(colTxt2))
			})
		})
	})
}

func (p *AppWindowPicker) row(w proto.AppWindow) {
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
	ui.Row().Style(s.Width(s.Fill), s.Height(64), s.Padding(0, 14, 0, 14), s.Align(s.Center), s.Gap(12), s.Radius(7), s.Background(colWhite)).Children(func() {
		ui.Box().Style(s.Width(34), s.Height(34), s.Radius(7), s.Align(s.Center), s.Justify(s.Center), s.Background(colBluePale)).Children(func() { chromeIcon(appWindowIcon, 19, colBlueD) })
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4), s.Align(s.Stretch)).Children(func() {
			ui.Text(w.Title).Style(s.SingleLine(true), s.FontSize(13), s.TextColor(colTxt)).Tooltip(w.Title)
			ui.Text(desc).Style(s.SingleLine(true), s.FontSize(11), s.TextColor(colTxt2))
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
			ui.Text(reason).Style(s.FontSize(12), s.TextColor(colTxt2))
		} else {
			deviceDialogButton(label, 84, 30, !active, func() { p.Open(w) })
		}
	})
}

// Show only windows the user already opened. No preview pulls or host-side
// thumbnails are needed, even when filtering or refreshing the catalog.
func (p *AppWindowPicker) previews() {
	ui.Row().Style(s.Height(26), s.Width(s.Fill), s.Align(s.Center)).Children(func() {
		ui.Textf("已打开 %d / %d", len(p.Opened), proto.MaxAppWindows).Style(s.FontSize(12), s.FontWeight(s.Bold), s.TextColor(colTxt))
		ui.Spacer()
		if len(p.Opened) > 1 && p.ToggleLayout != nil {
			label := "平铺窗口"
			if p.Tiled {
				label = "还原布局"
			}
			deviceDialogButton(label, 82, 26, false, p.ToggleLayout)
		}
	})
	ui.Row().Style(s.Width(s.Fill), s.Height(102), s.Gap(8), s.Align(s.Stretch)).Children(func() {
		for _, item := range p.Opened {
			key := item.WindowStream
			ui.Column().Key(key.Stream).Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Radius(7), s.BorderWidth(1), s.BorderColor(colLine), s.Background(colPage), s.Padding(4), s.Align(s.Stretch)).Children(func() {
				bg := s.RGB(0xE4, 0xEA, 0xF3)
				if item.Frame == nil {
					bg = colSessCanvas
				}
				b := ui.ButtonBase().Key("activate").Style(s.Width(s.Fill), s.Height(66), s.Radius(5), s.Align(s.Center), s.Justify(s.Center), s.Background(bg)).
					Label("切回 " + item.Title).Tooltip(item.Title).OnClick(func() {
					if p.Activate != nil {
						p.Activate(key)
					}
				})
				b.Style(s.Hover(s.BorderWidth(2), s.BorderColor(colBlueD)))
				b.Children(func() {
					if item.Frame != nil {
						ui.Image(func() ui.ImageSource { return item.Frame }).Fit(ui.Contain).Style(s.Width(s.Fill), s.Height(s.Fill)).PassThrough(true)
					} else {
						ui.Text(item.Status).Style(s.FontSize(11), s.TextColor(colSessInk), s.SingleLine(true)).PassThrough(true)
					}
				})
				ui.Row().Style(s.Height(26), s.Width(s.Fill), s.Padding(0, 3, 0, 3), s.Gap(4), s.Align(s.Center)).Children(func() {
					ui.Text(item.Title).Style(s.FontSize(11), s.TextColor(colTxt), s.Grow(1), s.MinWidth(0), s.SingleLine(true)).Tooltip(item.Title)
					if p.Close != nil {
						iconButton("关闭本地窗口 "+item.Title, iconClose, 20, 20, 12, false, func() { p.Close(key) })
					}
				})
			})
		}
	})
}
