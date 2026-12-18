package desktopui

import (
	"fmt"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const outboundLockMessage = "请先结束本机的协助会话，再连接其他设备。"

var (
	assistBlue   = style.RGB(47, 127, 247)
	assistBlueHi = style.RGB(72, 149, 250)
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

func (a *App) assistanceSidebar() {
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
	ui.Column().Style(style.Width(style.Fill), style.NoShrink(true), style.Padding(5, 6, 10, 6), style.Align(style.Stretch)).Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.Radius(5), style.Overflow(style.Clip), ui.GradientFill(ui.LinearGradient{From: assistBlue, To: assistBlueHi, Angle: 15}), style.Align(style.Stretch)).Children(func() {
			// Separate hit targets: Stop never expands the panel or acts on a replacement session.
			expand := ui.ButtonBase().Key("expand").Style(style.Width(style.Fill), style.Height(56), style.NoShrink(true)).Label("展开本机协助状态").Description(peer).Tooltip("展开本机协助状态").OnClick(action(func() {
				if a.activeAssistance().Session == s {
					a.assistExpanded = true
				}
			}))
			highlight := style.Background(style.RGBA(255, 255, 255, .12))
			expand.Style(style.Hover(highlight), style.Focused(highlight))
			expand.Children(func() {
				ui.Row().Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(0, 13, 0, 13), style.Gap(8), style.Align(style.Center)).PassThrough(true).Children(func() {
					ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(3), style.Align(style.Stretch)).PassThrough(true).Children(func() {
						ui.Text(title).Style(style.FontSize(16), style.FontWeight(style.Bold), style.TextColor(colWhite), style.SingleLine(true)).PassThrough(true)
						ui.Text(peer).Style(style.FontSize(12), style.TextColor(colWhite), style.SingleLine(true)).PassThrough(true)
					})
					chromeIcon(assistExpand, 17, colWhite).Style(style.NoShrink(true)).PassThrough(true)
				})
			})
			ui.Row().Style(style.Width(style.Fill), style.Height(36), style.Padding(0, 12, 6, 13), style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.Text(status).Style(style.FontSize(12), style.TextColor(colWhite), style.Grow(1), style.MinWidth(0), style.SingleLine(true))
				assistanceStopButton(stop, 90, 26, stopping || s.Disconnect == nil, func() { a.disconnectAssistance(s) })
			})
		})
	})
}

func (a *App) assistanceOverview() {
	c := ui.Current()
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
	width := c.Size().Get().Width
	var inset, titleSize, stopWidth float32 = 40, 29, 124
	if width < 640 {
		inset, titleSize, stopWidth = 18, 21, 113
	}
	ui.Column().Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill), style.Padding(0, 5, 5, 5), style.Align(style.Stretch)).Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.MinHeight(0), style.Align(style.Stretch), style.Radius(6), style.BorderWidth(1), style.BorderColor(colLine), style.Overflow(style.Clip), style.Background(colPage)).Children(func() {
			ui.Box().Style(style.Width(style.Fill), style.Height(160), style.NoShrink(true), style.Overflow(style.Clip), style.Background(assistBlue)).Children(func() {
				chromeIcon(assistGlyph, 176, style.RGBA(255, 255, 255, .14)).Style(style.Position(style.Absolute), style.Right(inset+82), style.Bottom(-22))
				ui.Row().Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(15, inset+12, 0, inset), style.Gap(12), style.Align(style.Center)).Children(func() {
					ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(7), style.Align(style.Start)).Children(func() {
						ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(18)).Children(func() {
							ui.Text(title).Style(style.FontSize(titleSize), style.FontWeight(style.Bold), style.TextColor(colWhite), style.MinWidth(0), style.Shrink(1), style.SingleLine(true))
							ui.Text(elapsed).Style(style.FontSize(titleSize), style.FontWeight(style.Bold), style.TextColor(colWhite), style.NoShrink(true), style.NoWrap(true))
						})
						ui.Text(desc).Style(style.FontSize(16), style.TextColor(colWhite), style.Width(style.Fill), style.SingleLine(true))
					})
					assistanceStopButton(stopAll, stopWidth, 29, stopDisabled, func() { a.disconnectAssistance(s) })
				})
				button := ui.ButtonBase().Key("collapse").Style(style.Position(style.Absolute), style.Top(5), style.Right(5), style.Width(32), style.Height(30), style.Radius(4)).
					Label("收起本机协助状态").Tooltip("收起本机协助状态").OnClick(action(func() { a.assistExpanded = false }))
				highlight := style.Background(style.RGBA(255, 255, 255, .2))
				button.Style(style.Hover(highlight), style.Focused(highlight))
				button.Children(func() { chromeIcon(assistFold, 20, colWhite) })
			})
			ui.ScrollView().Key("incoming-sessions").Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill)).Children(func() {
				ui.Column().Style(style.Width(style.Fill), style.Padding(26, inset, 20, inset), style.Gap(6), style.Align(style.Stretch)).Children(func() {
					source := "局域网协助设备"
					if s.WebInvite {
						source = "本次邀请的浏览器"
					} else if s.Public {
						source = "同账号公网设备"
						if s.ByID {
							source = "设备 ID 公网连接"
						}
					}
					ui.Text(source).Style(style.FontSize(14), style.TextColor(colTxt))
					ui.Row().Style(style.Width(style.Fill), style.Height(72), style.NoShrink(true), style.Padding(0, 15, 0, 15), style.Gap(15), style.Align(style.Center), style.Radius(5), style.Background(colWhite), style.BorderWidth(1), style.BorderColor(colLine)).Children(func() {
						deviceIcon(40)
						ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Align(style.Start), style.Gap(4)).Children(func() {
							ui.Text(s.Peer).Style(style.FontSize(14), style.TextColor(colTxt), style.Width(style.Fill), style.SingleLine(true))
							ui.Row().Style(style.Align(style.Center), style.Gap(5)).Children(func() {
								ui.Box().Style(style.Height(18), style.Padding(0, 3, 0, 3), style.BorderWidth(1), style.BorderColor(colLine), style.Radius(3), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
									ui.Text(kind).Style(style.FontSize(12), style.TextColor(colTxt2), style.NoWrap(true))
								})
								ui.Text("连接时长 "+elapsed).Style(style.FontSize(12), style.TextColor(colTxt2), style.SingleLine(true))
							})
						})
						assistanceStopButton(stop, 96, 25, stopDisabled, func() { a.disconnectAssistance(s) })
					})
					if stopping {
						ui.Text("正在结束协助会话…").Style(style.FontSize(12), style.TextColor(colTxt2))
					}
				})
			})
		})
	})
}

func assistanceStopButton(label string, w, h float32, disabled bool, run func()) {
	b := ui.ButtonBase().Style(style.Width(w), style.Height(h), style.NoShrink(true), style.Radius(4), style.BorderWidth(1), style.BorderColor(colLine), style.Background(colWhite), style.Align(style.Center), style.Justify(style.Center)).Label(label).Disabled(disabled).OnClick(action(run))
	fg := colTxt
	if disabled {
		fg = colTxt3
	} else {
		b.Style(style.Hover(style.Background(colField)), style.Focused(style.Background(colField)))
	}
	b.Children(func() { ui.Text(label).Style(style.FontSize(13), style.TextColor(fg)).PassThrough(true) })
}
