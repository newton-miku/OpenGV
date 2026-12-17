package desktopui

import "github.com/egoist/mygo/ui"

const (
	settingsSecurityTab = 1
	lanAccessLabel      = "允许局域网协助"
	guestAccessLabel    = "允许设备 ID 连接"
)

// Leaving the security settings hides anything revealed and discards unsaved guest secrets.
func (a *App) hideAssistanceSecrets() {
	a.assistCodeVisible = false
	a.Account.Desktop.Guest.showTemporary = false
	a.Account.Desktop.Guest.guestNewPermanent = ""
}

// LAN and signed-out device-ID receiving have distinct switches. Sharing a web invite
// needs neither; simply rendering or browsing these settings never enables a listener.
func (a *App) settingsSecurity(c *ui.Context) {
	settingsCard(c, func() {
		a.settingsLANAssistance(c.Key("lan-access"))
		if !a.AssistDemo && a.Account.Configured && a.Account.Username == "" && a.Account.Desktop.Guest.OnSet != nil {
			settingsDivider(c)
			a.settingsGuestAccess(c.Key("guest-access"))
		}
		settingsDivider(c)
		a.settingsAccountAccess(c.Key("account-access"))
		if a.AssistDemo {
			settingsDivider(c)
			settingsRow(c, iconLock, "客户端锁定", "仅演示设置，不会锁定客户端", a.Settings.LockClient, func() { a.Settings.LockClient = !a.Settings.LockClient })
		}
	})
}

func (a *App) settingsLANAssistance(c *ui.Context) {
	hint := "局域网内凭地址和验证码请求，每次须本机同意。仅共享画面、声音和获准的键鼠操作，不开放文件传输。"
	switch {
	case a.AssistDemo:
		hint = "演示开关，不会启动局域网接收。"
	case a.assistBusy:
		hint = "正在切换局域网接收状态，请稍候。"
	case a.OnSetAssistance == nil:
		hint = "当前客户端未配置局域网接收。"
	default:
	}
	settingsRow(c, iconAssist, lanAccessLabel, hint, a.RemoteAssistEnabled, a.assistanceToggle())
	if a.assistReceiver.Message != "" {
		ui.Text(c, a.assistReceiver.Message).Padding(4, 8).FillWidth().FontSize(12).TextColor(colTxt2)
	}
	if a.AssistDemo || !a.RemoteAssistEnabled || a.assistBusy || a.pendingAssistance() != nil || a.outboundBlocked() {
		return
	}
	if addr := a.assistReceiver.Address; addr != "" {
		ui.Text(c, "本机局域网地址："+addr).Padding(4, 8).FillWidth().FontSize(12).TextColor(colTxt)
	}
	if a.RemoteAssistCode != "" {
		code, eyeLabel, eyeIcon := "●●●●●●", "显示验证码", assistEyeClosed
		if a.assistCodeVisible {
			code, eyeLabel, eyeIcon = a.RemoteAssistCode, "隐藏验证码", iconEye
		}
		ui.Row(c).FillWidth().MinHeight(38).PaddingX(8).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "局域网验证码").FontSize(12).TextColor(colTxt2)
			ui.Text(c, code).Grow(1).MinWidth(0).SingleLine().FontSize(15).Bold().TextColor(colTxt)
			iconButton(c.Key("reveal-lan-code"), eyeLabel, eyeIcon, 26, 32, 20, false, func() { a.assistCodeVisible = !a.assistCodeVisible })
		})
	}
}

// Same-account policy and signed-in ID passwords already belong to the account screen.
// Show a navigation button, not a switch that looks as though it grants access.
func (a *App) settingsAccountAccess(c *ui.Context) {
	title, note, label := "允许同账号控制本设备", "当前客户端未配置账号远程接收。", "管理账号接收"
	var open func()
	p := &a.Account
	switch {
	case !a.AssistDemo && p.Configured && p.Desktop.OnMode != nil:
		if p.Username == "" {
			note = "登录后可管理同账号远控的接收方式。"
			if p.OnLogin != nil {
				label, open = "前往登录", func() { a.setNav(navAccount) }
			}
		} else {
			switch p.Desktop.Mode {
			case AccountReceiveAsk:
				note = "同账号远控须本机逐次确认。"
			case AccountReceiveTrusted:
				note = "同账号远控已允许免密。"
			default:
				note = "账号接收已关闭。"
			}
			if p.Desktop.OnRotateIDPassword != nil {
				note += "可在账户页管理设备 ID 验证。"
			}
			open = func() { a.setNav(navAccount) }
		}
	}
	ui.Row(c).FillWidth().MinHeight(64).Padding(8).Gap(12).AlignItems(ui.Center).Children(func() {
		chromeIcon(c, iconAccount, 24, colTxt)
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(3).AlignItems(ui.Stretch).Children(func() {
			ui.Text(c, title).FontSize(12).TextColor(colTxt)
			ui.Text(c, note).FontSize(10).TextColor(colTxt2)
		})
		if open != nil {
			settingsAction(c.Key("open-account"), label, open)
		}
	})
}

func (a *App) settingsGuestAccess(c *ui.Context) {
	g := &a.Account.Desktop.Guest
	var toggle func()
	if !g.Busy && (!a.Account.Busy || g.Enabled) {
		toggle = func() { g.OnSet(!g.Enabled) }
	}
	a.Account.profileNotice(c, profileGuest)
	settingsRow(c, iconLock, guestAccessLabel, "未登录本机的设备 ID 接收；对方须提供有效设备密码或由本机逐次同意。", g.Enabled, toggle)
	if g.Status != "" {
		ui.Text(c, g.Status).Padding(4, 8).FillWidth().FontSize(12).TextColor(colTxt2)
	}
	if g.Busy || !g.Enabled || assistID(g.DeviceID) == "" {
		return
	}
	ui.Column(c).FillWidth().Padding(4, 8, 12, 8).Gap(8).AlignItems(ui.Stretch).Children(func() {
		code, label := "● ● ● ● ● ● ● ● ● ●", "显示临时密码"
		if g.Temporary == "" {
			code = "—"
		}
		if g.showTemporary {
			code, label = g.Temporary, "隐藏临时密码"
		}
		ui.Row(c).FillWidth().Height(32).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "临时密码："+code).FontSize(13).TextColor(colTxt).Grow(1).SingleLine()
			var reveal, rotate func()
			if g.Temporary != "" && !g.PasswordBusy {
				reveal = func() { g.showTemporary = !g.showTemporary }
				rotate = g.OnRotateTemporary
			}
			accountButton(c.Key("guest-reveal"), label, reveal, false)
			accountButton(c.Key("guest-rotate"), "刷新临时密码", rotate, false)
		})
		state := "长期密码尚未设置，留空密码须本机同意"
		if g.Permanent {
			state = "已设置长期密码，可直接验证连接"
		}
		ui.Text(c, state).FontSize(12).TextColor(colTxt2)
		save := func() {
			if g.PasswordBusy || g.OnSetPassword == nil || g.guestNewPermanent == "" {
				return
			}
			s := g.guestNewPermanent
			g.guestNewPermanent = ""
			g.OnSetPassword(s)
		}
		accountInput(c.Key("guest-password"), &g.guestNewPermanent, "设置长期密码（至少 8 字节）", true, save)
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			var set, clear func()
			if !g.PasswordBusy && g.OnSetPassword != nil {
				if g.guestNewPermanent != "" {
					set = save
				}
				if g.Permanent {
					clear = func() { g.guestNewPermanent = ""; g.OnSetPassword("") }
				}
			}
			accountButton(c.Key("guest-save"), "保存长期密码", set, true)
			accountButton(c.Key("guest-clear"), "清除长期密码", clear, false)
		})
		if g.PasswordStatus != "" {
			ui.Text(c, g.PasswordStatus).FontSize(12).TextColor(colTxt2).FillWidth()
		}
	})
}
