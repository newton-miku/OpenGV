package desktopui

import (
	"strings"
	"unicode"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var assistTrash = lineIcon(`<path d="M4 6h16m-11 0V3h6v3M6 6l1 15h10l1-15M10 10v7m4-7v7"/>`)
var assistStar = lineIcon(`<path d="m12 3 2.8 5.7 6.2.9-4.5 4.4 1.1 6.2L12 17.3l-5.6 2.9 1.1-6.2L3 9.6l6.2-.9z"/>`)
var assistEyeClosed = lineIcon(`<path d="M3 9c2 4 5 6 9 6s7-2 9-6M7 13l-2 3m7-1v3m5-5 2 3"/>`)

func assistID(raw string) string {
	id := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, raw)
	if len(id) != 9 || id[0] == '0' {
		return ""
	}
	for i := range len(id) {
		if id[i] < '0' || id[i] > '9' {
			return ""
		}
	}
	return id
}

func formatAssistID(id string) string {
	if digits := assistID(id); digits != "" {
		return digits[:3] + " " + digits[3:6] + " " + digits[6:]
	}
	if id == "" {
		return "—"
	}
	return id
}

func (a *App) assistancePage() {
	ui.Text("远程协助").Style(style.FontSize(24), style.FontWeight(style.Bold), style.TextColor(colTxt))
	var previous homeAssistReceiver
	appSection(func() {
		a.firstUseHomeCard()
		space(16)
		// Protocol launches start here, so a saved login can also resume here.
		if !a.AssistDemo {
			when := profileLogin
			if a.Account.Username == "" && a.Account.Desktop.Guest.OnSet != nil {
				when = "每次成功开启访客接收、登录或恢复登录后"
			}
			a.Account.profileNotice(when)
			a.Account.receiveLoginNotice()
		}
		a.assistLocalCard(&previous)
		if a.Account.Configured && !a.AssistDemo {
			d := &a.Account.Desktop
			status := d.Status
			if a.Account.Username == "" && d.Guest.OnSet != nil {
				status = d.Guest.Status
			} else if d.ReceiveNotice != "" {
				ui.Text(d.ReceiveNotice).Style(style.Width(style.Fill), style.FontSize(12), style.TextColor(colTxt2))
			}
			if status != "" {
				ui.Text(status).Key("receiver-status").Style(style.Width(style.Fill), style.Padding(4, 8), style.FontSize(12), style.TextColor(colTxt2))
			}
		}
	})

	space(16)
	a.assistPartnerCard()
	appSection(func() {
		if a.assistStatus != "" {
			space(8)
			ui.Row().Key("assist-status").Style(style.Width(style.Fill), style.Padding(8, 12), style.Radius(4), style.Background(colBluePale), style.BorderWidth(1), style.BorderColor(style.RGB(0xC0, 0xD8, 0xFB))).Children(func() {
				ui.Text(a.assistStatus).Style(style.FontSize(12), style.TextColor(colTxt), style.Width(style.Fill))
			})
		}
	})

	space(10)
	ui.ButtonBase().Key("manual-entry").Style(style.Height(30)).Label("输入地址连接").OnClick(action(func() { a.setNav(navManual) })).Children(func() {
		ui.Text("输入地址连接").Style(style.FontSize(12), style.TextColor(colBlueD)).PassThrough(true)
	})
}

func assistSection(children func()) {
	ui.Column().Style(style.Width(style.Fill), style.Align(style.Stretch), style.Background(colWhite), style.Radius(4), style.BorderWidth(1), style.BorderColor(colLine)).Children(children)
}

// assistLocalCard shows the UU-style 本设备 card: a header row with the
// 允许他人远程协助 toggle, and a detail row with device ID, masked code and share.
func (a *App) assistLocalCard(previous *homeAssistReceiver) {
	c := ui.Current()
	on, toggle := a.localAssistSwitch()
	receiver, rotate := a.homeAssistReceiver(on)
	id, idColor := "暂未分配", colTxt2
	if receiver.id != "" {
		id = formatAssistID(receiver.id)
		if receiver.ready {
			idColor = colTxt
		}
	} else if !receiver.lan {
		id = "本机暂无号码记录"
		if a.Account.Desktop.GuestLookupPending {
			id = "正在获取设备 ID…"
		}
	}
	width := c.Size().Get().Width
	var inset float32 = 16
	if width < 720 {
		inset = 10
	}
	card := ui.Column().Role(ui.RoleGroup).Label("本设备").Style(style.Width(style.Fill), style.Align(style.Stretch), style.Background(colWhite), style.Radius(6), style.BorderWidth(1), style.BorderColor(colLine))
	// The reveal belongs to one receiver and one code. Also check the
	// identity at activation if the controller changed during a press.
	if *previous != receiver {
		*previous = receiver
		a.assistCodeVisible = false
	}
	current := func() bool {
		enabled, _ := a.localAssistSwitch()
		now, _ := a.homeAssistReceiver(enabled)
		return now == receiver
	}
	card.Children(func() {
		// ── Header row: title + toggle ───────────────────────────────────────
		ui.Row().Key("local-header").Style(style.Width(style.Fill), style.Height(52), style.NoShrink(true), style.Padding(0, inset, 0, inset), style.Gap(12), style.Align(style.Center), style.Background(colBluePale)).Children(func() {
			ui.Text("本设备").Style(style.FontSize(15), style.FontWeight(style.Bold), style.TextColor(colTxt), style.Grow(1))
			if !a.AssistDemo && a.Account.Username != "" && a.Account.Desktop.OnMode != nil {
				ui.Text(a.Account.Desktop.receiveSummary()).Style(style.FontSize(12), style.TextColor(colTxt2))
			}
			switchControl("允许他人远程协助", on, toggle)
		})
		settingsDivider()
		// ── Detail row: ID | code | share ─────────────────────────────────
		ui.Row().Key("local-detail").Style(style.Width(style.Fill), style.MinHeight(60), style.NoShrink(true), style.Padding(8, inset, 12, inset), style.Gap(12), style.Align(style.End)).Children(func() {
			// Device ID block
			ui.Column().Key("id-block").Style(style.Align(style.Start), style.Gap(2)).Children(func() {
				ui.Text("本机设备 ID").Style(style.FontSize(12), style.TextColor(colTxt2))
				ui.Text(id).Style(style.FontSize(22), style.FontWeight(style.Bold), style.TextColor(idColor), style.SingleLine(true))
				switch {
				case receiver.id == "" && !receiver.lan && a.Account.Desktop.GuestLookupPending:
				case receiver.id == "" && !receiver.lan && a.Account.Desktop.GuestLookupNotice != "":
					ui.Text(a.Account.Desktop.GuestLookupNotice).Style(style.FontSize(11), style.TextColor(colTxt2))
				case receiver.id == "" && !receiver.lan:
					ui.Text("可能暂未分配，或旧版未保存号码").Style(style.FontSize(11), style.TextColor(colTxt2))
				case receiver.id != "" && !on:
					ui.Text("已关闭接收").Style(style.FontSize(11), style.TextColor(colTxt2))
				case receiver.id != "" && !receiver.ready:
					ui.Text("接收尚未就绪").Style(style.FontSize(11), style.TextColor(colTxt2))
				}
			})
			ui.Spacer()
			// Only bind controls for the receiver that currently owns this code.
			if receiver.code != "" {
				code, eyeLabel, eyeIcon := "●●●●●●●●", "显示验证码", assistEyeClosed
				if a.assistCodeVisible {
					code, eyeLabel, eyeIcon = receiver.code, "隐藏验证码", iconEye
				}
				ui.Column().Key("code-controls").Style(style.Align(style.Start), style.Gap(2)).Children(func() {
					ui.Text("临时验证码").Style(style.FontSize(12), style.TextColor(colTxt2))
					ui.Row().Style(style.Align(style.Center), style.Gap(4)).Children(func() {
						ui.Text(code).Style(style.FontSize(15), style.FontWeight(style.Bold), style.TextColor(colTxt), style.SingleLine(true))
						iconButton(eyeLabel, eyeIcon, 24, 28, 18, false, func() {
							if current() {
								a.assistCodeVisible = !a.assistCodeVisible
							}
						})
						if rotate != nil {
							ui.ButtonBase().Key("rotate-code").Label("刷新验证码").Style(style.Padding(2, 6), style.Radius(4)).OnClick(action(func() {
								if current() {
									a.assistCodeVisible = false
									rotate()
								}
							})).Children(func() { ui.Text("刷新").Style(style.FontSize(12), style.TextColor(colBlueD)).PassThrough(true) })
						}
					})
					hint := "对方输入设备 ID 和验证码即可发起协助"
					if receiver.lan {
						hint = "局域网内请使用本机地址和验证码"
					}
					ui.Text(hint).Style(style.FontSize(11), style.TextColor(colTxt3))
				})
			} else if !receiver.ready {
				// A ready receiver with no temporary code keeps the compact share row.
				ui.Column().Key("code-block").Style(style.Align(style.Start), style.Gap(2)).Children(func() {
					ui.Text("临时验证码").Style(style.FontSize(12), style.TextColor(colTxt2))
					ui.Text("●●●●●●●●").Style(style.FontSize(15), style.FontWeight(style.Bold), style.TextColor(colTxt3), style.SingleLine(true))
				})
			}
			// Share button
			reason := a.shareInviteBlockReason()
			b := ui.ButtonBase().Key("share").Style(style.Width(100), style.Height(32), style.NoShrink(true), style.Radius(4), style.Align(style.Center), style.Justify(style.Center)).Label("复制并分享").Disabled(reason != "")
			fg := colWhite
			if reason != "" {
				b.Style(style.Background(colField)).Description(reason).Tooltip(reason)
				fg = colTxt2
			} else {
				s := a.WebInvite.State
				b.Style(style.Background(colBlueD)).Description("生成一次性邀请链接并复制，不会同意远控请求").OnClick(action(func() {
					if a.WebInvite.State == s && a.shareInviteBlockReason() == "" {
						a.OnCreateWebInvite()
					}
				}))
			}
			b.Children(func() {
				ui.Text("复制并分享").Style(style.FontSize(13), style.TextColor(fg), style.NoWrap(true)).PassThrough(true)
			})
		})
	})
}

// Compare the receiver owner as well as the ID and code when a previous
// frame gets clicked. A remembered ID is display-only, never a credential.
type homeAssistReceiver struct {
	id, user, code string
	lan, ready     bool
}

func (a *App) homeAssistReceiver(on bool) (homeAssistReceiver, func()) {
	p, d := &a.Account, &a.Account.Desktop
	r := homeAssistReceiver{id: a.DisplayDeviceID(), user: p.Username, lan: a.AssistDemo || !p.Configured}
	if !on {
		return r, nil
	}
	if r.lan {
		// Standalone LAN/demo uses an address. Do not pair it with a stale broker ID.
		r.ready = r.id == "" && !a.assistBusy
	} else if r.id != "" && r.id == a.CurrentDeviceID() && !p.Busy {
		if r.user == "" {
			r.ready = !d.Guest.PasswordBusy // CurrentDeviceID excludes an unready guest lease.
		} else {
			r.ready = !d.Applying && !d.IDPasswordBusy
		}
	}
	if !r.ready {
		return r, nil
	}
	code, rotate := a.localAssistCode()
	r.code = code
	return r, rotate
}

func (a *App) submitAssist() {
	if a.outboundBlocked() {
		a.assistStatus = outboundLockMessage
		return
	}
	if a.AssistDemo {
		a.assistStatus = "设备 ID 寻址尚未接入，可使用下方的「输入地址连接」。"
		return
	}
	id := assistID(a.RemotePartnerID)
	if id == "" {
		return
	}
	if id == a.CurrentDeviceID() {
		a.partnerPassword = ""
		a.assistStatus = "输入的是本机设备 ID。"
		return
	}
	for _, d := range a.Account.Devices {
		if assistID(d.ID) == id {
			a.partnerPassword = ""
			a.assistStatus = "同账号设备请从「我的设备」进入详情页后发起远控，无需协助密码。"
			return
		}
	}
	if !a.Account.Configured || a.Account.Username == "" || a.Account.Desktop.OnConnectID == nil {
		a.partnerPassword = ""
		a.assistStatus = "主控端请先登录；接收方无需登录，可直接通过设备 ID 接收。"
		return
	}
	if a.Account.Busy || a.Account.Desktop.OnCancel != nil {
		return
	}
	password := a.partnerPassword
	a.partnerPassword, a.assistStatus = "", ""
	a.Account.Desktop.OnConnectID(id, password)
}

func (a *App) assistPartnerCard() {
	c := ui.Current()
	assistSection(func() {
		ui.Column().Style(style.Width(style.Fill), style.MinHeight(60), style.NoShrink(true), style.Padding(13, 15), style.Gap(4), style.Align(style.Start)).Children(func() {
			ui.Text("远控伙伴设备").Style(style.FontSize(16), style.FontWeight(style.Bold), style.TextColor(colTxt))
			ui.Text("跨账号或访客设备使用设备 ID；同账号设备请从「我的设备」远控").Style(style.FontSize(11), style.TextColor(colTxt2), style.Width(style.Fill))
		})
		settingsDivider()
		ui.Column().Style(style.Width(style.Fill), style.Padding(23, 15, 16, 15), style.Align(style.Stretch)).Children(func() {
			ui.Row().Key("partner-label").Style(style.Height(26), style.Width(style.Fill), style.Align(style.Center)).Children(func() {
				ui.Text("伙伴的设备ID").Style(style.FontSize(12), style.TextColor(colTxt2))
				ui.Spacer()
				ui.ButtonBase().Key("paste-share").Style(style.Height(26), style.Padding(0, 6, 0, 6), style.Radius(4)).Label("粘贴协助信息").
					Description("从剪贴板填写伙伴设备 ID 和临时验证码，不会自动连接").Disabled(func() bool { revision(); return a.outboundBlocked() }).
					OnClick(action(func() {
						if !a.outboundBlocked() {
							a.pasteAssistance(c.Clipboard().Text())
						}
					})).Children(func() {
					ui.Text("粘贴协助信息").Style(style.FontSize(12), style.TextColor(colBlueD)).PassThrough(true)
				})
			})
			space(10)
			ui.Row().Style(style.Width(style.Fill), style.Height(32), style.NoShrink(true), style.Gap(12), style.Align(style.Center)).Children(func() {
				partner := editSignal(&a.RemotePartnerID)
				ui.TextInputBase(partner).
					Placeholder("请输入设备ID").
					OnSubmit(action(a.submitAssist)).Key("partner-id").Style(style.Width(170), style.MinWidth(50), style.Shrink(1), style.Height(32), style.Padding(0, 10, 0, 10), style.Radius(4), style.Background(colWhite), style.BorderWidth(1), style.BorderColor(colLine), style.FontSize(13), style.TextColor(colTxt)).Label("伙伴的设备ID").
					OnChange(func() {
						if a.assistStatus != "" || a.partnerPassword != "" {
							a.assistStatus, a.partnerPassword = "", ""
							Refresh()
						}
					})
				valid := ui.NewMemo(func() bool {
					revision()
					return !a.outboundBlocked() && assistID(partner.Get()) != ""
				})
				ui.DynamicOn(valid.Get, func(valid bool) {
					bg := style.RGB(191, 191, 191)
					if valid {
						bg = colBlueD
					}
					ui.ButtonBase().Key("connect").Style(style.Width(124), style.MinWidth(64), style.Shrink(1), style.Height(32), style.Radius(4), style.Background(bg), style.Align(style.Center), style.Justify(style.Center)).Label("连接").Disabled(!valid).OnClick(action(a.submitAssist)).Children(func() {
						ui.Text("连接").Style(style.FontSize(13), style.TextColor(colWhite)).PassThrough(true)
					})
				})
			})
			space(10)
			ui.TextInputBase(editSignal(&a.partnerPassword)).Placeholder("留空请求对方同意，或输入临时／永久设备密码").Password(true).OnSubmit(action(a.submitAssist)).Key("partner-device-password").Style(style.Width(style.Fill), style.Height(32), style.Padding(0, 10, 0, 10), style.Radius(4), style.Background(colWhite), style.BorderWidth(1), style.BorderColor(colLine), style.FontSize(12), style.TextColor(colTxt)).Label("对方设备密码")
			appSection(func() {
				if d := &a.Account.Desktop; d.Outgoing != "" {
					ui.Text(d.Outgoing).Style(style.FontSize(12), style.TextColor(colTxt2), style.Width(style.Fill))
					if d.OnCancel != nil {
						accountButton("取消或关闭连接", d.OnCancel, false)
					}
				}
				space(16)
				settingsDivider()
				space(12)
				ui.Row().Style(style.Height(26), style.Width(style.Fill), style.NoShrink(true), style.Align(style.Center)).Children(func() {
					ui.Text("最近连接").Style(style.FontSize(13), style.TextColor(colTxt))
					ui.Spacer()
					ui.ButtonBase().Key("clear-recent").Style(style.Width(80), style.Height(26), style.Align(style.Center), style.Justify(style.Center)).Label("清除记录").Disabled(len(a.AssistRecent) == 0).OnClick(action(func() { a.AssistRecent = nil })).Children(func() {
						ui.Row().Style(style.Gap(4), style.Align(style.Center)).PassThrough(true).Children(func() {
							chromeIcon(assistTrash, 15, colTxt)
							ui.Text("清除记录").Style(style.FontSize(12), style.TextColor(colTxt)).PassThrough(true)
						})
					})
				})
				space(6)
				if len(a.AssistRecent) == 0 {
					ui.Text("暂无记录").Style(style.FontSize(12), style.TextColor(colTxt3))
				}
				for i, recent := range a.AssistRecent {
					ui.Row().Key(i).Style(style.Width(132), style.Height(28), style.Radius(4), style.BorderWidth(1), style.BorderColor(colLine), style.Align(style.Center)).Children(func() {
						ui.ButtonBase().Key("choose").Style(style.Grow(1), style.Height(27), style.Padding(0, 8, 0, 8)).Label("使用设备ID " + recent).OnClick(action(func() { a.RemotePartnerID = recent; a.assistStatus, a.partnerPassword = "", "" })).Children(func() {
							ui.Row().Style(style.Align(style.Center), style.Gap(6)).PassThrough(true).Children(func() {
								chromeIcon(assistStar, 15, colTxt3)
								ui.Text(recent).Style(style.FontSize(12), style.TextColor(colTxt)).PassThrough(true)
							})
						})
						iconButton("删除记录 "+recent, iconClose, 28, 27, 12, false, func() {
							if i < len(a.AssistRecent) && a.AssistRecent[i] == recent {
								a.AssistRecent = append(a.AssistRecent[:i], a.AssistRecent[i+1:]...)
							}
						})
					})
				}
			})

		})
	})
}
