package desktopui

import (
	"strings"

	"github.com/egoist/mygo/ui"
)

type AccountDevice struct {
	ID, Name        string
	Online, Current bool
	ViewAvailable   bool
}

// AccountPage contains presentation state only. Session tokens and device
// enrollment secrets are owned by the account controller outside this package.
type AccountPage struct {
	Configured          bool
	Busy                bool
	Username, Message   string
	Devices             []AccountDevice
	OnLogin             func(user, password string)
	OnRegister          func(user, password string)
	OnForgot            func(user string)
	OnReset             func(user, code, password string)
	OnRefresh, OnLogout func()
	OnRemove            func(id string)
	Desktop             AccountDesktopControls
	Profile             ProfileShareControls
	loginGeneration     uint64 // Invalidates open partner prompts on identity changes.
	loginName, password string
	confirmID           string
	resetMode           bool
	resetCode           string
}

// SetDirectory replaces the visible account list on the UI thread.
func (p *AccountPage) SetDirectory(username string, devices []AccountDevice) {
	if p.Username != username {
		p.loginGeneration++
		p.confirmID = ""
		p.password = ""
		p.Desktop.idNewPermanent, p.Desktop.idShowTemporary = "", false
	}
	p.Username, p.Devices = username, devices
	for _, d := range devices {
		if p.confirmID == d.ID {
			return
		}
	}
	p.confirmID = ""
}

func (p *AccountPage) submitRegister() {
	user := strings.TrimSpace(p.loginName)
	if p.Busy || p.OnRegister == nil || user == "" || p.password == "" {
		return
	}
	pw := p.password
	p.password = ""
	p.Message = ""
	p.OnRegister(user, pw)
}

func (p *AccountPage) enterReset() {
	p.resetMode, p.resetCode, p.password, p.Message = true, "", "", ""
}

// LeaveReset returns to the login form and forgets any typed code or password.
func (p *AccountPage) LeaveReset() {
	p.resetMode, p.resetCode, p.password = false, "", ""
}

func (p *AccountPage) sendReset() {
	user := strings.TrimSpace(p.loginName)
	if p.Busy || p.OnForgot == nil || user == "" {
		return
	}
	p.Message = ""
	p.OnForgot(user)
}

func (p *AccountPage) submitReset() {
	user, code := strings.TrimSpace(p.loginName), strings.TrimSpace(p.resetCode)
	if p.Busy || p.OnReset == nil || user == "" || code == "" || p.password == "" {
		return
	}
	pw := p.password
	p.password, p.resetCode, p.Message = "", "", ""
	p.OnReset(user, code, pw)
}

func (p *AccountPage) resetForm(c *ui.Context) {
	ui.Text(c, "找回密码").FontSize(16).Bold().TextColor(colTxt)
	p.profileNotice(c, "重置密码后会自动登录。"+profileLogin)
	user := strings.TrimSpace(p.loginName)
	accountInput(c.Key("reset-name"), &p.loginName, "注册邮箱", false, p.sendReset)
	var send func()
	if !p.Busy && user != "" {
		send = p.sendReset
	}
	accountButton(c.Key("reset-send"), "发送验证码", send, false)
	accountInput(c.Key("reset-code"), &p.resetCode, "邮件验证码（6 位数字）", false, p.submitReset)
	accountInput(c.Key("reset-password"), &p.password, "新密码", true, p.submitReset)
	var submit, back func()
	if !p.Busy && user != "" && strings.TrimSpace(p.resetCode) != "" && p.password != "" {
		submit = p.submitReset
	}
	accountButton(c.Key("reset-submit"), "重置密码并登录", submit, true)
	if !p.Busy {
		back = func() { p.LeaveReset(); p.Message = "" }
	}
	accountButton(c.Key("reset-back"), "返回登录", back, false)
	ui.Text(c, "验证码会发送到注册邮箱，10 分钟内有效；没收到请检查垃圾邮件，1 分钟后可重新发送。新密码 8–128 位，只能使用英文字母、数字和英文符号（不能含空格），且至少包含两种字符类型；重置后所有设备都需要重新登录。").FontSize(12).TextColor(colTxt2).FillWidth()
}

func (p *AccountPage) submit() {
	user := strings.TrimSpace(p.loginName)
	if p.Busy || p.OnLogin == nil || user == "" || p.password == "" {
		return
	}
	pw := p.password
	p.password = ""
	p.Message = ""
	p.OnLogin(user, pw)
}

// CurrentDeviceID is the broker-issued routing label for this installation's
// current account or guest lease. Read it only on the UI thread. LAN access
// still uses the peer's address, a temporary code and local consent.
func (a *App) CurrentDeviceID() string {
	if a.Account.Username == "" {
		if g := a.Account.Desktop.Guest; a.Account.Configured && g.Enabled && !g.Busy {
			return assistID(g.DeviceID)
		}
		return ""
	}
	for _, d := range a.Account.Devices {
		if !d.Current {
			continue
		}
		if id := assistID(d.ID); id != "" {
			return id
		}
	}
	return ""
}

// DisplayDeviceID is only a label. A remembered guest ID does not grant a
// lease, make this host reachable, or allow its temporary code to be shared.
func (a *App) DisplayDeviceID() string {
	if current := a.CurrentDeviceID(); current != "" {
		return current
	}
	if a.Account.Configured && a.Account.Username == "" {
		return assistID(a.Account.Desktop.GuestDisplayID)
	}
	return ""
}

func (a *App) accountPage(c *ui.Context) {
	p := &a.Account
	ui.Text(c, "账户").FontSize(24).Bold().TextColor(colTxt)
	space(c, 16)
	ui.Scroll(c.Key("account-scroll")).Grow(1).MinHeight(0).FillWidth().Children(func() {
		ui.Column(c).FillWidth().Padding(16).Gap(12).Radius(6).Background(colWhite).Border(1, colLine).AlignItems(ui.Stretch).Children(func() {
			switch {
			case !p.Configured:
				ui.Text(c, "此版本未配置账户服务器。仍可使用局域网与地址连接。").FontSize(13).TextColor(colTxt2).FillWidth()
			case p.Username == "" && p.resetMode:
				p.resetForm(c.Key("account-reset"))
			case p.Username == "":
				ui.Row(c.Key("account-header")).FillWidth().Height(80).Shrink(0).Radius(6).
					Gradient(colHero1, colHero2, 115).Padding(20, 24).AlignItems(ui.Center).Gap(16).Children(func() {
					ui.Box(c).Size(48, 48).Radius(24).Background(ui.RGBA(255, 255, 255, 0.18)).Center().Children(func() {
						chromeIcon(c, iconAccount, 26, colWhite)
					})
					ui.Column(c).Gap(4).Children(func() {
						ui.Text(c, "登录 OpenGV").FontSize(16).Bold().TextColor(colWhite)
						ui.Text(c, "登录账户以使用设备 ID 远控").FontSize(11).TextColor(ui.RGBA(255, 255, 255, 0.72))
					})
				})
				p.profileNotice(c, "注册成功后会自动登录。"+profileLogin)
				accountInput(c.Key("account-name"), &p.loginName, "邮箱", false, p.submit)
				accountInput(c.Key("account-password"), &p.password, "账户密码", true, p.submit)
				var submit func()
				if !p.Busy && p.OnLogin != nil && strings.TrimSpace(p.loginName) != "" && p.password != "" {
					submit = p.submit
				}
				accountButton(c.Key("account-login"), "登录", submit, true)
				if p.OnRegister != nil || p.OnForgot != nil {
					ui.Row(c.Key("account-secondary")).FillWidth().Gap(8).Children(func() {
						if p.OnRegister != nil {
							var reg func()
							if !p.Busy && strings.TrimSpace(p.loginName) != "" && p.password != "" {
								reg = p.submitRegister
							}
							accountButton(c.Key("account-register"), "注册新账户", reg, false)
						}
						if p.OnForgot != nil {
							var forgot func()
							if !p.Busy {
								forgot = p.enterReset
							}
							accountButton(c.Key("account-forgot"), "忘记密码", forgot, false)
						}
					})
				}
				ui.Text(c, "注册请使用 QQ、163、Gmail、Outlook 等常见邮箱作为账号，密码 8–128 位，只能使用英文字母、数字和英文符号（不能含空格），且至少包含两种字符类型。账户由管理员开通或自助创建。").FontSize(12).TextColor(colTxt2).FillWidth()
				p.profileSharing(c.Key("device-profile"))
			default:
				ui.Row(c.Key("account-logged-header")).FillWidth().MinHeight(80).Shrink(0).Radius(6).
					Gradient(colHero1, colHero2, 115).Padding(16, 24).AlignItems(ui.Center).Gap(16).Children(func() {
					ui.Box(c).Size(48, 48).Radius(24).Background(ui.RGBA(255, 255, 255, 0.18)).Center().Children(func() {
						chromeIcon(c, iconAccount, 26, colWhite)
					})
					ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
						ui.Text(c, p.Username).FontSize(15).Bold().TextColor(colWhite).SingleLine()
						ui.Text(c, "已登录").FontSize(11).TextColor(ui.RGBA(255, 255, 255, 0.72))
					})
					var refresh, logout func()
					if !p.Busy {
						refresh, logout = p.OnRefresh, p.OnLogout
					}
					accountButton(c.Key("account-refresh"), "刷新", refresh, false)
					accountButton(c.Key("account-logout"), "退出", logout, false)
				})
				p.profileSharing(c.Key("device-profile"))
				p.desktopSettings(c.Key("account-desktop"))
				ui.Text(c, "此账户的设备").FontSize(15).Bold().TextColor(colTxt)
				for _, d := range p.Devices {
					p.deviceRow(c.Key(d.ID), d, a.outboundBlocked())
				}
				ui.Text(c, "设备退出后会从账号列表消失，但仍保留设备 ID，可重新登录。离线仅表示暂时未连接账户服务。").FontSize(12).TextColor(colTxt2).FillWidth()
			}
			msg := p.Message
			if msg == "" && p.Busy {
				msg = "正在处理…"
			}
			if msg != "" {
				ui.Text(c, msg).FontSize(12).TextColor(colTxt2).FillWidth()
			}
		})
	})
}

func (p *AccountPage) deviceRow(c *ui.Context, d AccountDevice, outboundBlocked bool) {
	ui.Row(c).FillWidth().MinHeight(53).Padding(6, 8).Gap(8).AlignItems(ui.Center).Border(1, colLine).Radius(4).Children(func() {
		state := "离线"
		if d.Online {
			state = "在线"
		}
		if d.Current {
			state += " · 本机"
		}
		ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
			ui.Text(c, d.Name).FontSize(13).Bold().TextColor(colTxt).SingleLine()
			ui.Text(c, formatAssistID(d.ID)+" · "+state).FontSize(11).TextColor(colTxt2).SingleLine()
		})
		if !d.Current && p.Desktop.OnConnect != nil && p.confirmID != d.ID {
			var connect func()
			if d.Online && !outboundBlocked && !p.Busy && p.Desktop.OnCancel == nil {
				connect = func() { p.Desktop.OnConnect(d.ID) }
			}
			accountButton(c.Key("public-connect"), "公网远控", connect, true)
		}
		if d.Current || p.OnRemove == nil {
			return
		}
		if p.confirmID == d.ID {
			accountButton(c.Key("cancel-remove"), "取消", func() { p.confirmID = "" }, false)
			var remove func()
			if !p.Busy {
				remove = func() { p.confirmID = ""; p.OnRemove(d.ID) }
			}
			accountButton(c.Key("confirm-remove"), "确认退出", remove, true)
		} else {
			var selectRemove func()
			if !p.Busy {
				selectRemove = func() { p.confirmID = d.ID }
			}
			accountButton(c.Key("remove"), "让设备退出登录", selectRemove, false)
		}
	})
}

func accountInput(c *ui.Context, value *string, label string, password bool, submit func()) {
	field := ui.TextInputBase(c, value).FillWidth().Height(38).PaddingX(10).Radius(4).Background(colField).
		Border(1, colLine).Label(label).Placeholder(label).TextColor(colTxt).FontSize(13).OnSubmit(submit)
	if password {
		field.Password()
	}
}

func accountButton(c *ui.Context, label string, run func(), primary bool) {
	button, bg, text := ui.Button, colField, colTxt
	if run == nil {
		text = colTxt3
	} else if primary {
		button, bg, text = ui.PrimaryButton, colBlueD, colWhite
	}
	// Keep the existing account palette and compact box; MyGo supplies the label and interaction.
	button(c, label).Height(36).MinWidth(60).Padding(0, 12).Radius(4).BorderWidth(0).
		Background(bg).TextColor(text).FontSize(12).Label(label).Disabled(run == nil).OnClick(run)
}
