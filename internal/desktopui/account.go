package desktopui

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type AccountDevice struct {
	ID, Name        string
	Online, Current bool
	ViewAvailable   bool
	Profile         DeviceProfile
}

// AccountPage contains presentation state only. Session tokens and device
// enrollment secrets are owned by the account controller outside this package.
type AccountPage struct {
	Configured        bool
	Busy              bool
	Username, Message string
	Devices           []AccountDevice
	// Same-account thumbnails only. JPEG bytes are immutable and may be
	// handed to the selected session via its private launch pipe.
	Wallpaper           func(deviceID string) ui.ImageSource
	WallpaperJPEG       func(deviceID string) []byte
	OnLogin             func(user, password string)
	OnQRLogin           func()
	QRLogin             *QRLogin
	OnRegister          func(user, password string)
	OnForgot            func(user string)
	OnReset             func(user, code, password string)
	OnRefresh, OnLogout func()
	OnRemove            func(id string)
	Desktop             AccountDesktopControls
	Profile             ProfileShareControls
	loginGeneration     uint64 // Invalidates open partner prompts on identity changes.
	loginName, password string
	removal             *deviceRemoval
	onDirectoryChange   func() // Active account detail only; unbound on navigation.
	resetMode           bool
	resetCode           string
}

// SetDirectory replaces the visible account list on the UI thread.
func (p *AccountPage) SetDirectory(username string, devices []AccountDevice) {
	if p.Username != username {
		p.CancelQRLogin()
		p.Wallpaper, p.WallpaperJPEG = nil, nil
		p.loginGeneration++
		p.removal = nil
		p.Message = ""
		p.password = ""
		p.Desktop.idNewPermanent, p.Desktop.idShowTemporary = "", false
	}
	p.Username, p.Devices = username, devices
	if r := p.removal; r != nil && !p.matchesPeer(r.peer) {
		p.removal = nil
	}
	if p.onDirectoryChange != nil {
		p.onDirectoryChange()
	}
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

func (p *AccountPage) resetForm() {
	ui.Text("找回密码").Style(s.FontSize(16), s.FontWeight(s.Bold), s.TextColor(colTxt))
	appSection(func() { p.profileNotice("重置密码后会自动登录。" + profileLogin) })
	appSection(p.receiveLoginNotice)
	user := accountInput(&p.loginName, "注册邮箱", false, p.sendReset)
	appSection(func() {
		var send func()
		if !p.Busy && p.OnForgot != nil && strings.TrimSpace(user.Get()) != "" {
			send = p.sendReset
		}
		accountButton("发送验证码", send, false)
	})
	code := accountInput(&p.resetCode, "邮件验证码（6 位数字）", false, p.submitReset)
	password := accountInput(&p.password, "新密码", true, p.submitReset)
	appSection(func() {
		var submit, back func()
		if !p.Busy && p.OnReset != nil && strings.TrimSpace(user.Get()) != "" && strings.TrimSpace(code.Get()) != "" && password.Get() != "" {
			submit = p.submitReset
		}
		accountButton("重置密码并登录", submit, true)
		if !p.Busy {
			back = func() { p.LeaveReset(); p.Message = "" }
		}
		accountButton("返回登录", back, false)
	})
	ui.Text("验证码会发送到注册邮箱，10 分钟内有效；没收到请检查垃圾邮件，1 分钟后可重新发送。新密码 8–128 位，只能使用英文字母、数字和英文符号（不能含空格），且至少包含两种字符类型；重置后所有设备都需要重新登录。").Style(s.FontSize(12), s.TextColor(colTxt2), s.Width(s.Fill))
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

func (a *App) accountPage() {
	p := &a.Account
	ui.OnCleanup(p.CancelQRLogin)
	ui.Text("账户").Style(s.FontSize(24), s.FontWeight(s.Bold), s.TextColor(colTxt))
	space(16)
	ui.ScrollView().Key("account-scroll").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(16), s.Gap(12), s.Radius(6), s.Background(colWhite), s.BorderWidth(1), s.BorderColor(colLine), s.Align(s.Stretch)).Children(func() {
			// Only an identity or form transition should replace the editors.
			type page struct {
				configured, reset bool
				user              string
				qr                *QRLogin
			}
			ui.DynamicOn(func() page {
				revision()
				return page{p.Configured, p.resetMode, p.Username, p.QRLogin}
			}, func(state page) {
				switch {
				case !state.configured:
					ui.Text("此版本未配置账户服务器。仍可使用局域网与地址连接。").Style(s.FontSize(13), s.TextColor(colTxt2), s.Width(s.Fill))
				case state.user == "" && state.reset:
					p.resetForm()
				case state.user == "" && state.qr != nil:
					p.qrLoginForm(state.qr)
				case state.user == "":
					p.loginForm()
				default:
					a.signedInAccount()
				}
			})
			appSection(func() {
				msg := p.Message
				if msg == "" && p.Busy {
					msg = "正在处理…"
				}
				if msg != "" {
					ui.Text(msg).Style(s.FontSize(12), s.TextColor(colTxt2), s.Width(s.Fill))
				}
			})
		})
	})
}

func (p *AccountPage) loginForm() {
	ui.Row().Key("account-header").Style(s.Width(s.Fill), s.Height(80), s.NoShrink(true), s.Radius(6), ui.GradientFill(ui.LinearGradient{From: colHero1, To: colHero2, Angle: 115}), s.Padding(20, 24), s.Align(s.Center), s.Gap(16)).Children(func() {
		ui.Box().Style(s.Width(48), s.Height(48), s.Radius(24), s.Background(s.RGBA(255, 255, 255, 0.18)), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			chromeIcon(iconAccount, 26, colWhite)
		})
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
			ui.Text("登录 OpenGV").Style(s.FontSize(16), s.FontWeight(s.Bold), s.TextColor(colWhite))
			ui.Text("登录账户以使用设备 ID 远控").Style(s.FontSize(11), s.TextColor(s.RGBA(255, 255, 255, 0.72)))
		})
		appSection(p.qrLoginSwitch)
	})
	appSection(func() { p.profileNotice("注册成功后会自动登录。" + profileLogin) })
	appSection(p.receiveLoginNotice)
	user := accountInput(&p.loginName, "邮箱", false, p.submit)
	password := accountInput(&p.password, "账户密码", true, p.submit)
	ready := ui.NewMemo(func() bool { return strings.TrimSpace(user.Get()) != "" && password.Get() != "" })
	appSection(func() {
		var submit, register, forgot func()
		if !p.Busy {
			if ready.Get() {
				if p.OnLogin != nil {
					submit = p.submit
				}
				register = p.submitRegister
			}
			forgot = p.enterReset
		}
		accountButton("登录", submit, true)
		if p.OnRegister != nil || p.OnForgot != nil {
			ui.Row().Key("account-secondary").Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
				if p.OnRegister != nil {
					accountButton("注册新账户", register, false)
				}
				if p.OnForgot != nil {
					accountButton("忘记密码", forgot, false)
				}
			})
		}
	})
	ui.Text("注册请使用 QQ、163、Gmail、Outlook 等常见邮箱作为账号，密码 8–128 位，只能使用英文字母、数字和英文符号（不能含空格），且至少包含两种字符类型。账户由管理员开通或自助创建。").Style(s.FontSize(12), s.TextColor(colTxt2), s.Width(s.Fill))
	appSection(p.profileSharing)
}

func (a *App) signedInAccount() {
	p := &a.Account
	appSection(func() {
		ui.Row().Key("account-logged-header").Style(s.Width(s.Fill), s.MinHeight(80), s.NoShrink(true), s.Radius(6), ui.GradientFill(ui.LinearGradient{From: colHero1, To: colHero2, Angle: 115}), s.Padding(16, 24), s.Align(s.Center), s.Gap(16)).Children(func() {
			ui.Box().Style(s.Width(48), s.Height(48), s.Radius(24), s.Background(s.RGBA(255, 255, 255, 0.18)), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				chromeIcon(iconAccount, 26, colWhite)
			})
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
				ui.Text(p.Username).Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(colWhite), s.SingleLine(true))
				ui.Text("已登录").Style(s.FontSize(11), s.TextColor(s.RGBA(255, 255, 255, 0.72)))
			})
			var refresh, logout func()
			if !p.Busy {
				refresh, logout = p.OnRefresh, p.OnLogout
			}
			accountButton("刷新", refresh, false)
			accountButton("退出", logout, false)
		})
		p.profileSharing()
	})
	a.desktopSettings()
	ui.Text("此账户的设备").Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(colTxt))
	appSection(func() {
		for _, d := range p.Devices {
			a.deviceRow(d)
		}
	})
	ui.Text("设备退出后会从账号列表消失，但仍保留设备 ID，可重新登录。离线仅表示暂时未连接账户服务。").Style(s.FontSize(12), s.TextColor(colTxt2), s.Width(s.Fill))
}

func (a *App) deviceRow(d AccountDevice) {
	p := &a.Account
	ui.Row().Key(d.ID).Style(s.Width(s.Fill), s.MinHeight(53), s.Padding(6, 8), s.Gap(8), s.Align(s.Center), s.BorderWidth(1), s.BorderColor(colLine), s.Radius(4)).Children(func() {
		state := "离线"
		if d.Online {
			state = "在线"
		}
		if d.Current {
			state += " · 本机"
		}
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
			ui.Text(d.Name).Style(s.FontSize(13), s.FontWeight(s.Bold), s.TextColor(colTxt), s.SingleLine(true))
			ui.Text(formatAssistID(d.ID)+" · "+state).Style(s.FontSize(11), s.TextColor(colTxt2), s.SingleLine(true))
		})
		if !d.Current && p.Desktop.OnConnect != nil {
			var connect func()
			if d.Online && !a.outboundBlocked() && !p.Busy && p.Desktop.OnCancel == nil {
				connect = func() { p.Desktop.OnConnect(d.ID) }
			}
			accountButton("公网远控", connect, true)
		}
		if d.Current || p.OnRemove == nil {
			return
		}
		accountButton("让设备退出登录", a.removeDeviceAction(d, navAccount), false)
	})
}

func accountInput(value *string, label string, password bool, submit func()) *ui.Signal[string] {
	text := editSignal(value)
	ui.TextInputBase(text).Placeholder(label).Password(password).OnSubmit(action(submit)).
		Key(label).Style(s.Width(s.Fill), s.Height(38), s.Padding(0, 10, 0, 10), s.Radius(4), s.Background(colField), s.BorderWidth(1), s.BorderColor(colLine), s.TextColor(colTxt), s.FontSize(13)).Label(label)
	return text
}

func accountButton(label string, run func(), primary bool) {
	button, bg, text := ui.Button[string], colField, colTxt
	if run == nil {
		text = colTxt3
	} else if primary {
		button, bg, text = ui.PrimaryButton[string], colBlueD, colWhite
	}
	// Keep the existing account palette and compact box; MyGo supplies the label and interaction.
	button(label).Key(label).Style(s.Height(36), s.MinWidth(60), s.Padding(0, 12), s.Radius(4), s.BorderWidth(0),
		s.Background(bg), s.TextColor(text), s.FontSize(12)).Label(label).Disabled(run == nil).OnClick(action(run))
}
