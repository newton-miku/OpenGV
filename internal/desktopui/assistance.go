package desktopui

import (
	"strings"
	"unicode"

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

func (a *App) assistancePage(c *ui.Context) {
	ui.Text(c, "远程协助").FontSize(24).Bold().TextColor(colTxt)
	a.firstUseHomeCard(c.Key("first-use-guide"))
	space(c, 16)
	// Protocol launches start here, so a saved login can also resume here.
	if !a.AssistDemo {
		when := profileLogin
		if a.Account.Username == "" && a.Account.Desktop.Guest.OnSet != nil {
			when = "每次成功开启访客接收、登录或恢复登录后"
		}
		a.Account.profileNotice(c, when)
	}
	a.assistLocalCard(c.Key("assistance-local"))
	if a.Account.Configured && !a.AssistDemo {
		d := &a.Account.Desktop
		status := d.Status
		if a.Account.Username == "" && d.Guest.OnSet != nil {
			status = d.Guest.Status
		}
		if status != "" {
			ui.Text(c.Key("receiver-status"), status).FillWidth().Padding(4, 8).FontSize(12).TextColor(colTxt2)
		}
	}
	space(c, 16)
	a.assistPartnerCard(c.Key("assistance-partner"))
	if a.assistStatus != "" {
		space(c, 8)
		ui.Row(c.Key("assist-status")).FillWidth().Padding(8, 12).Radius(4).Background(colBluePale).Border(1, ui.RGB(0xC0, 0xD8, 0xFB)).Children(func() {
			ui.Text(c, a.assistStatus).FontSize(12).TextColor(colTxt).FillWidth()
		})
	}
	space(c, 10)
	ui.ButtonBase(c.Key("manual-entry")).Height(30).Label("输入地址连接").OnClick(func() { a.setNav(navManual) }).Children(func() {
		ui.Text(c, "输入地址连接").FontSize(12).TextColor(colBlueD).PassThrough()
	})
}

func assistSection(c *ui.Context, children func()) {
	ui.Column(c).FillWidth().AlignItems(ui.Stretch).Background(colWhite).Radius(4).Border(1, colLine).Children(children)
}

// assistLocalCard shows the UU-style 本设备 card: a header row with the
// 允许他人远程协助 toggle, and a detail row with device ID, masked code and share.
func (a *App) assistLocalCard(c *ui.Context) {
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
	width, _ := c.Size()
	var inset float32 = 16
	if width < 720 {
		inset = 10
	}

	card := ui.Column(c).Role(ui.RoleGroup).Label("本设备").FillWidth().AlignItems(ui.Stretch).
		Background(colWhite).Radius(6).Border(1, colLine)
	// MyGo consumes a click after rebuilding the view. Give replacement controls
	// a new identity so a press on the previous code cannot act on this one.
	binding := ui.Local(card, "code-controls", func() homeCodeBinding { return homeCodeBinding{} })
	if binding.receiver != receiver {
		binding.receiver = receiver
		binding.generation++
		a.assistCodeVisible = false
	}
	card.Children(func() {
		// ── Header row: title + toggle ───────────────────────────────────────
		ui.Row(c.Key("local-header")).FillWidth().Height(52).Shrink(0).PaddingX(inset).Gap(12).
			AlignItems(ui.Center).Background(colBluePale).Children(func() {
			ui.Text(c, "本设备").FontSize(15).Bold().TextColor(colTxt).Grow(1)
			switchControl(c.Key("assist-toggle"), "允许他人远程协助", on, toggle)
		})

		settingsDivider(c)

		// ── Detail row: ID | code | share ─────────────────────────────────
		ui.Row(c.Key("local-detail")).FillWidth().MinHeight(60).Shrink(0).Padding(8, inset, 12, inset).
			Gap(12).AlignItems(ui.End).Children(func() {
			// Device ID block
			ui.Column(c.Key("id-block")).AlignItems(ui.Start).Gap(2).Children(func() {
				ui.Text(c, "本机设备 ID").FontSize(12).TextColor(colTxt2)
				ui.Text(c, id).FontSize(22).Bold().TextColor(idColor).SingleLine()
				switch {
				case receiver.id == "" && !receiver.lan && a.Account.Desktop.GuestLookupPending:
				case receiver.id == "" && !receiver.lan && a.Account.Desktop.GuestLookupNotice != "":
					ui.Text(c, a.Account.Desktop.GuestLookupNotice).FontSize(11).TextColor(colTxt2)
				case receiver.id == "" && !receiver.lan:
					ui.Text(c, "可能暂未分配，或旧版未保存号码").FontSize(11).TextColor(colTxt2)
				case receiver.id != "" && !on:
					ui.Text(c, "已关闭接收").FontSize(11).TextColor(colTxt2)
				case receiver.id != "" && !receiver.ready:
					ui.Text(c, "接收尚未就绪").FontSize(11).TextColor(colTxt2)
				}
			})
			ui.Spacer(c)
			// Only bind controls for the receiver that currently owns this code.
			if receiver.code != "" {
				code, eyeLabel, eyeIcon := "●●●●●●●●", "显示验证码", assistEyeClosed
				if a.assistCodeVisible {
					code, eyeLabel, eyeIcon = receiver.code, "隐藏验证码", iconEye
				}
				ui.Column(c.Key(binding.generation)).AlignItems(ui.Start).Gap(2).Children(func() {
					ui.Text(c, "临时验证码").FontSize(12).TextColor(colTxt2)
					ui.Row(c).AlignItems(ui.Center).Gap(4).Children(func() {
						ui.Text(c, code).FontSize(15).Bold().TextColor(colTxt).SingleLine()
						iconButton(c.Key("reveal-code"), eyeLabel, eyeIcon, 24, 28, 18, false, func() {
							a.assistCodeVisible = !a.assistCodeVisible
						})
						if rotate != nil {
							ui.ButtonBase(c.Key("rotate-code")).Label("刷新验证码").Padding(2, 6).Radius(4).OnClick(func() {
								a.assistCodeVisible = false
								rotate()
							}).Children(func() { ui.Text(c, "刷新").FontSize(12).TextColor(colBlueD).PassThrough() })
						}
					})
					hint := "对方输入设备 ID 和验证码即可发起协助"
					if receiver.lan {
						hint = "局域网内请使用本机地址和验证码"
					}
					ui.Text(c, hint).FontSize(11).TextColor(colTxt3)
				})
			} else if !receiver.ready {
				// A ready receiver with no temporary code keeps the compact share row.
				ui.Column(c.Key("code-block")).AlignItems(ui.Start).Gap(2).Children(func() {
					ui.Text(c, "临时验证码").FontSize(12).TextColor(colTxt2)
					ui.Text(c, "●●●●●●●●").FontSize(15).Bold().TextColor(colTxt3).SingleLine()
				})
			}
			// Share button
			reason := a.shareInviteBlockReason()
			b := ui.ButtonBase(c.Key("share")).Size(100, 32).Shrink(0).Radius(4).Center().Label("复制并分享").Disabled(reason != "")
			fg := colWhite
			if reason != "" {
				b.Background(colField).Description(reason).Tooltip(reason)
				fg = colTxt2
			} else {
				s := a.WebInvite.State
				b.Background(colBlueD).Description("生成一次性邀请链接并复制，不会同意远控请求").OnClick(func() {
					if a.WebInvite.State == s && a.shareInviteBlockReason() == "" {
						a.OnCreateWebInvite()
					}
				})
			}
			b.Children(func() { ui.Text(c, "复制并分享").FontSize(13).TextColor(fg).NoWrap().PassThrough() })
		})
	})
}

// Compare the receiver owner as well as the ID and code when a previous
// frame gets clicked. A remembered ID is display-only, never a credential.
type homeAssistReceiver struct {
	id, user, code string
	lan, ready     bool
}

type homeCodeBinding struct {
	receiver   homeAssistReceiver
	generation uint64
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

func (a *App) assistPartnerCard(c *ui.Context) {
	assistSection(c, func() {
		ui.Column(c).FillWidth().MinHeight(60).Shrink(0).Padding(13, 15).Gap(4).AlignItems(ui.Start).Children(func() {
			ui.Text(c, "远控伙伴设备").FontSize(16).Bold().TextColor(colTxt)
			ui.Text(c, "跨账号或访客设备使用设备 ID；同账号设备请从「我的设备」远控").FontSize(11).TextColor(colTxt2).FillWidth()
		})
		settingsDivider(c)
		ui.Column(c).FillWidth().Padding(23, 15, 16, 15).AlignItems(ui.Stretch).Children(func() {
			ui.Row(c.Key("partner-label")).Height(26).FillWidth().AlignItems(ui.Center).Children(func() {
				ui.Text(c, "伙伴的设备ID").FontSize(12).TextColor(colTxt2)
				ui.Spacer(c)
				ui.ButtonBase(c.Key("paste-share")).Height(26).PaddingX(6).Radius(4).Label("粘贴协助信息").
					Description("从剪贴板填写伙伴设备 ID 和临时验证码，不会自动连接").Disabled(a.outboundBlocked()).
					OnClick(func() {
						if !a.outboundBlocked() {
							a.pasteAssistance(c.ReadClipboard())
						}
					}).Children(func() { ui.Text(c, "粘贴协助信息").FontSize(12).TextColor(colBlueD).PassThrough() })
			})
			space(c, 10)
			ui.Row(c).FillWidth().Height(32).Shrink(0).Gap(12).AlignItems(ui.Center).Children(func() {
				ui.TextInputBase(c.Key("partner-id"), &a.RemotePartnerID).Width(170).MinWidth(50).Shrink(1).Height(32).PaddingX(10).Radius(4).
					Background(colWhite).Border(1, colLine).Label("伙伴的设备ID").Placeholder("请输入设备ID").FontSize(13).TextColor(colTxt).
					OnChange(func() { a.assistStatus, a.partnerPassword = "", "" }).OnSubmit(a.submitAssist)
				valid := !a.outboundBlocked() && assistID(a.RemotePartnerID) != ""
				bg := ui.RGB(191, 191, 191)
				if valid {
					bg = colBlueD
				}
				ui.ButtonBase(c.Key("connect")).Width(124).MinWidth(64).Shrink(1).Height(32).Radius(4).Background(bg).Center().Label("连接").Disabled(!valid).OnClick(a.submitAssist).Children(func() {
					ui.Text(c, "连接").FontSize(13).TextColor(colWhite).PassThrough()
				})
			})
			space(c, 10)
			ui.TextInputBase(c.Key("partner-device-password"), &a.partnerPassword).FillWidth().Height(32).PaddingX(10).Radius(4).Background(colWhite).Border(1, colLine).Label("对方设备密码").Placeholder("留空请求对方同意，或输入临时／永久设备密码").FontSize(12).TextColor(colTxt).Password().OnSubmit(a.submitAssist)
			if d := &a.Account.Desktop; d.Outgoing != "" {
				ui.Text(c, d.Outgoing).FontSize(12).TextColor(colTxt2).FillWidth()
				if d.OnCancel != nil {
					accountButton(c.Key("cancel-id-session"), "取消或关闭连接", d.OnCancel, false)
				}
			}
			space(c, 16)
			settingsDivider(c)
			space(c, 12)
			ui.Row(c).Height(26).FillWidth().Shrink(0).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "最近连接").FontSize(13).TextColor(colTxt)
				ui.Spacer(c)
				ui.ButtonBase(c.Key("clear-recent")).Size(80, 26).Center().Label("清除记录").Disabled(len(a.AssistRecent) == 0).OnClick(func() { a.AssistRecent = nil }).Children(func() {
					ui.Row(c).Gap(4).AlignItems(ui.Center).PassThrough().Children(func() {
						chromeIcon(c, assistTrash, 15, colTxt)
						ui.Text(c, "清除记录").FontSize(12).TextColor(colTxt).PassThrough()
					})
				})
			})
			space(c, 6)
			if len(a.AssistRecent) == 0 {
				ui.Text(c, "暂无记录").FontSize(12).TextColor(colTxt3)
			}
			for i, recent := range a.AssistRecent {
				ui.Row(c.Key(i)).Width(132).Height(28).Radius(4).Border(1, colLine).AlignItems(ui.Center).Children(func() {
					ui.ButtonBase(c.Key("choose")).Grow(1).Height(27).PaddingX(8).Label("使用设备ID " + recent).OnClick(func() { a.RemotePartnerID = recent; a.assistStatus, a.partnerPassword = "", "" }).Children(func() {
						ui.Row(c).AlignItems(ui.Center).Gap(6).PassThrough().Children(func() {
							chromeIcon(c, assistStar, 15, colTxt3)
							ui.Text(c, recent).FontSize(12).TextColor(colTxt).PassThrough()
						})
					})
					iconButton(c.Key("forget"), "删除记录 "+recent, iconClose, 28, 27, 12, false, func() { a.AssistRecent = append(a.AssistRecent[:i], a.AssistRecent[i+1:]...) })
				})
			}
		})
	})
}
