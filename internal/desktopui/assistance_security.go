package desktopui

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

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
func (a *App) settingsSecurity() {
	settingsCard(func() {
		appSection(a.settingsLANAssistance)
		ui.Show(func() bool {
			revision()
			return !a.AssistDemo && a.Account.Configured && a.Account.Username == "" && a.Account.Desktop.Guest.OnSet != nil
		}, func() {
			settingsDivider()
			a.settingsGuestAccess()
		})
		settingsDivider()
		appSection(func() {
			a.settingsAccountAccess()
			if a.AssistDemo {
				settingsDivider()
				settingsRow(iconLock, "客户端锁定", "仅演示设置，不会锁定客户端", a.Settings.LockClient, func() { a.Settings.LockClient = !a.Settings.LockClient })
			}
		})
	})
}

func (a *App) settingsLANAssistance() {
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
	settingsRow(iconAssist, lanAccessLabel, hint, a.RemoteAssistEnabled, a.assistanceToggle())
	if a.assistReceiver.Message != "" {
		ui.Text(a.assistReceiver.Message).Style(style.Padding(4, 8), style.Width(style.Fill), style.FontSize(12), style.TextColor(colTxt2))
	}
	if a.AssistDemo || !a.RemoteAssistEnabled || a.assistBusy || a.pendingAssistance() != nil || a.outboundBlocked() {
		return
	}
	if addr := a.assistReceiver.Address; addr != "" {
		ui.Text("本机局域网地址："+addr).Style(style.Padding(4, 8), style.Width(style.Fill), style.FontSize(12), style.TextColor(colTxt))
	}
	if a.RemoteAssistCode != "" {
		code, eyeLabel, eyeIcon := "●●●●●●", "显示验证码", assistEyeClosed
		if a.assistCodeVisible {
			code, eyeLabel, eyeIcon = a.RemoteAssistCode, "隐藏验证码", iconEye
		}
		ui.Row().Style(style.Width(style.Fill), style.MinHeight(38), style.Padding(0, 8, 0, 8), style.Gap(8), style.Align(style.Center)).Children(func() {
			ui.Text("局域网验证码").Style(style.FontSize(12), style.TextColor(colTxt2))
			ui.Text(code).Style(style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.FontSize(15), style.FontWeight(style.Bold), style.TextColor(colTxt))
			iconButton(eyeLabel, eyeIcon, 26, 32, 20, false, func() { a.assistCodeVisible = !a.assistCodeVisible })
		})
	}
}

// Same-account policy and signed-in ID passwords already belong to the account screen.
// Show a navigation button, not a switch that looks as though it grants access.
func (a *App) settingsAccountAccess() {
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
	ui.Row().Style(style.Width(style.Fill), style.MinHeight(64), style.Padding(8), style.Gap(12), style.Align(style.Center)).Children(func() {
		chromeIcon(iconAccount, 24, colTxt)
		ui.Column().Style(style.Grow(1), style.Basis(0), style.MinWidth(0), style.Gap(3), style.Align(style.Stretch)).Children(func() {
			ui.Text(title).Style(style.FontSize(12), style.TextColor(colTxt))
			ui.Text(note).Style(style.FontSize(10), style.TextColor(colTxt2))
		})
		if open != nil {
			settingsAction(label, open)
		}
	})
}

func (a *App) settingsGuestAccess() {
	g := &a.Account.Desktop.Guest
	appSection(func() {
		var toggle func()
		if !g.Busy && (!a.Account.Busy || g.Enabled) {
			toggle = func() { g.OnSet(!g.Enabled) }
		}
		a.Account.profileNotice(profileGuest)
		settingsRow(iconLock, guestAccessLabel, "未登录本机的设备 ID 接收；对方须提供有效设备密码或由本机逐次同意。", g.Enabled, toggle)
		if g.Status != "" {
			ui.Text(g.Status).Style(style.Padding(4, 8), style.Width(style.Fill), style.FontSize(12), style.TextColor(colTxt2))
		}
	})

	ui.Show(func() bool {
		revision()
		return !g.Busy && g.Enabled && assistID(g.DeviceID) != ""
	}, func() {
		ui.Column().Style(style.Width(style.Fill), style.Padding(4, 8, 12, 8), style.Gap(8), style.Align(style.Stretch)).Children(func() {
			appSection(func() {
				code, label := "● ● ● ● ● ● ● ● ● ●", "显示临时密码"
				if g.Temporary == "" {
					code = "—"
				}
				if g.showTemporary {
					code, label = g.Temporary, "隐藏临时密码"
				}
				ui.Row().Style(style.Width(style.Fill), style.Height(32), style.Gap(8), style.Align(style.Center)).Children(func() {
					ui.Text("临时密码："+code).Style(style.FontSize(13), style.TextColor(colTxt), style.Grow(1), style.SingleLine(true))
					var reveal, rotate func()
					if g.Temporary != "" && !g.PasswordBusy {
						reveal = func() { g.showTemporary = !g.showTemporary }
						rotate = g.OnRotateTemporary
					}
					accountButton(label, reveal, false)
					accountButton("刷新临时密码", rotate, false)
				})
				state := "长期密码尚未设置，留空密码须本机同意"
				if g.Permanent {
					state = "已设置长期密码，可直接验证连接"
				}
				ui.Text(state).Style(style.FontSize(12), style.TextColor(colTxt2))
			})

			save := func() {
				if g.PasswordBusy || g.OnSetPassword == nil || g.guestNewPermanent == "" {
					return
				}
				s := g.guestNewPermanent
				g.guestNewPermanent = ""
				g.OnSetPassword(s)
			}
			password := accountInput(&g.guestNewPermanent, "设置长期密码（至少 8 字节）", true, save)
			appSection(func() {
				ui.Row().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
					var set, clear func()
					if !g.PasswordBusy && g.OnSetPassword != nil {
						if password.Get() != "" {
							set = save
						}
						if g.Permanent {
							clear = func() { g.guestNewPermanent = ""; g.OnSetPassword("") }
						}
					}
					accountButton("保存长期密码", set, true)
					accountButton("清除长期密码", clear, false)
				})
				if g.PasswordStatus != "" {
					ui.Text(g.PasswordStatus).Style(style.FontSize(12), style.TextColor(colTxt2), style.Width(style.Fill))
				}
			})
		})

	})
}
