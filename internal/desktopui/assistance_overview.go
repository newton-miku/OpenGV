package desktopui

import (
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"
)

const outboundLockMessage = "请先结束本机的协助会话，再连接其他设备。"

var (
	assistBlue   = ui.RGB(47, 127, 247)
	assistBlueHi = ui.RGB(72, 149, 250)
	assistGlyph  = lineIcon(`<path d="M13 4h6a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-3m7 8h5m-2-3v3M3 4h.01M3 8a4 4 0 0 0 4-4M3 12a8 8 0 0 0 8-8"/>`)
	assistExpand = lineIcon(`<path d="M14 4h6v6M20 4l-7 7M4 14v6h6M4 20l7-7"/>`)
	assistFold   = lineIcon(`<path d="M20 4l-6 6m0-5v5h5M4 20l6-6m-5 0h5v5"/>`)
)

func (a *App) outboundBlocked() bool { return a.activeAssistance().Session != nil }

func (a *App) blockOutboundAction() bool {
	if !a.outboundBlocked() {
		return false
	}
	a.ConnectStatus = outboundLockMessage
	return true
}

func assistanceElapsed(d time.Duration) string {
	s := max(int64(0), int64(d/time.Second))
	return fmt.Sprintf("%02d:%02d:%02d", s/3600, (s/60)%60, s%60)
}

func assistanceLabels(s *AssistanceSession) (title, description, kind, stop string) {
	if s.WebInvite {
		return "网页协助已连接", "当前有 1 个受邀浏览器可观看并控制此电脑", "网页协助", "结束网页协助"
	}
	if s.Public && s.FilesOnly {
		return "文件会话进行中", "已与 1 台同账号设备建立文件会话", "仅文件", "结束文件会话"
	}
	if s.WatchOnly {
		return "本机被观看中", "当前有 1 台设备正在观看此电脑", "仅观看", "断开观看"
	}
	return "本机被控中", "当前有 1 台设备正在控制此电脑", "远程控制", "断开远控"
}

func (a *App) assistanceStopping(s *AssistanceSession) bool {
	if s.WebInvite {
		return a.assistEnding || a.WebInvite.State == "stopping"
	}
	return a.assistEnding || (!s.Public && a.assistBusy)
}

func (a *App) assistanceSidebar(c *ui.Context) {
	state := a.activeAssistance()
	s := state.Session
	if s == nil {
		return
	}
	title, _, _, stop := assistanceLabels(s)
	peer := s.Peer
	if peer == "" {
		peer = "未提供设备名称"
	}
	peer = "对端：" + peer
	stopping := a.assistanceStopping(s)
	status := assistanceElapsed(state.Elapsed)
	if stopping {
		status = "正在结束…"
	}
	ui.Column(c).FillWidth().Shrink(0).Padding(5, 6, 10, 6).AlignItems(ui.Stretch).Children(func() {
		ui.Column(c).FillWidth().Radius(5).Clip().Gradient(assistBlue, assistBlueHi, 15).AlignItems(ui.Stretch).Children(func() {
			// Separate hit targets: Stop never expands the panel or acts on a replacement session.
			expand := ui.ButtonBase(c.Key("expand")).FillWidth().Height(56).Shrink(0).Label("展开本机协助状态").Description(peer).Tooltip("展开本机协助状态").OnClick(func() {
				if a.activeAssistance().Session == s {
					a.assistExpanded = true
				}
			})
			if expand.Hovered() || expand.Focused() {
				expand.Background(ui.RGBA(255, 255, 255, .12))
			}
			expand.Children(func() {
				ui.Row(c).Fill().PaddingX(13).Gap(8).AlignItems(ui.Center).PassThrough().Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(3).AlignItems(ui.Stretch).PassThrough().Children(func() {
						ui.Text(c, title).FontSize(16).Bold().TextColor(colWhite).SingleLine().PassThrough()
						ui.Text(c, peer).FontSize(12).TextColor(colWhite).SingleLine().PassThrough()
					})
					chromeIcon(c, assistExpand, 17, colWhite).Shrink(0).PassThrough()
				})
			})
			ui.Row(c).FillWidth().Height(36).Padding(0, 12, 6, 13).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, status).FontSize(12).TextColor(colWhite).Grow(1).MinWidth(0).SingleLine()
				assistanceStopButton(c.Key("stop-compact"), stop, 90, 26, stopping || s.Disconnect == nil, func() { a.disconnectAssistance(s) })
			})
		})
	})
}

func (a *App) assistanceOverview(c *ui.Context) {
	state := a.activeAssistance()
	s := state.Session
	if s == nil {
		return
	}
	title, desc, kind, stop := assistanceLabels(s)
	stopAll := "断开所有远控"
	if s.WebInvite {
		stopAll = "结束本次网页协助"
	} else if s.Public && s.FilesOnly {
		stopAll = "结束所有文件会话"
	} else if s.WatchOnly {
		stopAll = "断开所有观看"
	}
	stopping := a.assistanceStopping(s)
	stopDisabled := stopping || s.Disconnect == nil
	elapsed := assistanceElapsed(state.Elapsed)
	width, _ := c.Size()
	var inset, titleSize, stopWidth float32 = 40, 29, 124
	if width < 640 {
		inset, titleSize, stopWidth = 18, 21, 113
	}
	ui.Column(c).Grow(1).MinHeight(0).FillWidth().Padding(0, 5, 5, 5).AlignItems(ui.Stretch).Children(func() {
		ui.Column(c).Fill().MinHeight(0).AlignItems(ui.Stretch).Radius(6).Border(1, colLine).Clip().Background(colPage).Children(func() {
			ui.Box(c).FillWidth().Height(160).Shrink(0).Clip().Background(assistBlue).Children(func() {
				chromeIcon(c, assistGlyph, 176, ui.RGBA(255, 255, 255, .14)).Absolute().Right(inset + 82).Bottom(-22)
				ui.Row(c).Fill().Padding(15, inset+12, 0, inset).Gap(12).AlignItems(ui.Center).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(7).AlignItems(ui.Start).Children(func() {
						ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(18).Children(func() {
							ui.Text(c, title).FontSize(titleSize).Bold().TextColor(colWhite).MinWidth(0).Shrink(1).SingleLine()
							ui.Text(c, elapsed).FontSize(titleSize).Bold().TextColor(colWhite).Shrink(0).NoWrap()
						})
						ui.Text(c, desc).FontSize(16).TextColor(colWhite).FillWidth().SingleLine()
					})
					assistanceStopButton(c.Key("stop-all"), stopAll, stopWidth, 29, stopDisabled, func() { a.disconnectAssistance(s) })
				})
				button := ui.ButtonBase(c.Key("collapse")).Absolute().Top(5).Right(5).Size(32, 30).Radius(4).
					Label("收起本机协助状态").Tooltip("收起本机协助状态").OnClick(func() { a.assistExpanded = false })
				if button.Focused() || button.Hovered() {
					button.Background(ui.RGBA(255, 255, 255, .2))
				}
				button.Children(func() { chromeIcon(c, assistFold, 20, colWhite) })
			})
			ui.Scroll(c.Key("incoming-sessions")).Grow(1).MinHeight(0).FillWidth().Children(func() {
				ui.Column(c).FillWidth().Padding(26, inset, 20, inset).Gap(6).AlignItems(ui.Stretch).Children(func() {
					source := "局域网协助设备"
					if s.WebInvite {
						source = "本次邀请的浏览器"
					} else if s.Public {
						source = "同账号公网设备"
						if s.ByID {
							source = "设备 ID 公网连接"
						}
					}
					ui.Text(c, source).FontSize(14).TextColor(colTxt)
					ui.Row(c).FillWidth().Height(72).Shrink(0).PaddingX(15).Gap(15).AlignItems(ui.Center).
						Radius(5).Background(colWhite).Border(1, colLine).Children(func() {
						deviceIcon(c, 40)
						ui.Column(c).Grow(1).MinWidth(0).AlignItems(ui.Start).Gap(4).Children(func() {
							ui.Text(c, s.Peer).FontSize(14).TextColor(colTxt).FillWidth().SingleLine()
							ui.Row(c).AlignItems(ui.Center).Gap(5).Children(func() {
								ui.Box(c).Height(18).PaddingX(3).Border(1, colLine).Radius(3).Center().Children(func() {
									ui.Text(c, kind).FontSize(12).TextColor(colTxt2).NoWrap()
								})
								ui.Text(c, "连接时长 "+elapsed).FontSize(12).TextColor(colTxt2).SingleLine()
							})
						})
						assistanceStopButton(c.Key("stop-peer"), stop, 96, 25, stopDisabled, func() { a.disconnectAssistance(s) })
					})
					if stopping {
						ui.Text(c, "正在结束协助会话…").FontSize(12).TextColor(colTxt2)
					}
				})
			})
		})
	})
}

func assistanceStopButton(c *ui.Context, label string, w, h float32, disabled bool, action func()) {
	b := ui.ButtonBase(c).Size(w, h).Shrink(0).Radius(4).Border(1, colLine).Background(colWhite).
		Label(label).Disabled(disabled).OnClick(action).Center()
	fg := colTxt
	if disabled {
		fg = colTxt3
	} else if b.Hovered() || b.Focused() {
		b.Background(colField)
	}
	b.Children(func() { ui.Text(c, label).FontSize(13).TextColor(fg).PassThrough() })
}
