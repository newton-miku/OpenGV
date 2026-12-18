package desktopui

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	settingsSecurityTab = 1
	lanAccessLabel      = "允许局域网协助"
	guestAccessLabel    = "允许设备 ID 连接"
	accountAccessLabel  = "允许账号和设备 ID 连接"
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

// The home switch and Security control the same signed-in receiver. Password
// editors remain on the account page and keep their own visibility lifecycle.
func (a *App) settingsAccountAccess() {
	p := &a.Account
	d := &p.Desktop
	configured := !a.AssistDemo && p.Configured && d.OnMode != nil
	if configured && p.Username != "" {
		on, toggle := a.localAssistSwitch()
		note := d.receiveSummary()
		if !on && !d.Applying {
			if d.ReceiveOnLogin {
				note += "。下次登录仍会尝试开启。"
			} else if d.ResumeMode == AccountReceiveAsk {
				note += "。重新开启后逐次确认。"
			} else {
				note += "。重新开启后同账号免密。"
			}
		}
		settingsRow(iconAccount, accountAccessLabel, note, on, toggle)
		ui.Column().Style(style.Width(style.Fill), style.Padding(0, 8, 12, 8), style.Gap(8), style.Align(style.Stretch)).Children(func() {
			ask, trusted := "逐次确认", "同账号免密"
			if !on {
				ask, trusted = "开启逐次确认", "开启同账号免密"
			}
			ui.Row().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
				settingsAction(ask, p.receiveAction(AccountReceiveAsk))
				settingsAction(trusted, p.receiveAction(AccountReceiveTrusted))
			})
			if !on && (d.ReceiveOnLogin || d.ReceiveNotice != "") {
				settingsAction("保持关闭", p.receiveAction(AccountReceiveOff))
			}
			ui.Text("仅同账号设备目录中的远控请求可免密。手输设备 ID 仍需设备密码或本机确认，观看和文件请求每次都需同意。").Style(style.FontSize(12), style.TextColor(colTxt2))
			ui.Text("关闭接收或切换确认方式会结束当前接入的公网会话。").Style(style.FontSize(12), style.TextColor(colTxt2))
			d.receiveMessages()
			if d.OnRotateIDPassword != nil {
				settingsAction("管理设备密码", func() { a.setNav(navAccount) })
			}
		})
		return
	}
	note := "当前客户端未配置账号远程接收。"
	if configured {
		note = "登录后默认允许同账号免密远控，可在此改为逐次确认或关闭。"
	} else if d.Status != "" {
		note = d.Status
	}
	ui.Row().Style(style.Width(style.Fill), style.MinHeight(64), style.Padding(8), style.Gap(12), style.Align(style.Center)).Children(func() {
		chromeIcon(iconAccount, 24, colTxt)
		ui.Column().Style(style.Grow(1), style.Basis(0), style.MinWidth(0), style.Gap(3), style.Align(style.Stretch)).Children(func() {
			ui.Text("允许同账号控制本设备").Style(style.FontSize(12), style.TextColor(colTxt))
			ui.Text(note).Style(style.FontSize(10), style.TextColor(colTxt2))
		})
		if configured && p.OnLogin != nil {
			settingsAction("前往登录", func() { a.setNav(navAccount) })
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
