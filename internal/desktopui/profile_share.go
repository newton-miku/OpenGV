package desktopui

import (
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Presentation only: the action is supplied by the controller while a login
// or receiving guest lease is active. Rendering never triggers collection.
type ProfileShareControls struct {
	Automatic bool // known before login and independent of the current target
	Busy      bool
	Status    string
	Active    func() bool // read-only; lease or login may expire between render and click
	OnShare   func()
}

const (
	profileFields = "设备类型、系统和版本、主板、CPU、显卡、物理内存、一个网卡 MAC 和 OpenGV 随机生成的本机 UUID。"
	profileLogin  = "每次登录或启动时恢复登录成功后"
	profileGuest  = "每次成功开启访客接收后"
)

// The policy is visible before there is a valid target or a share button.
func (p *AccountPage) profileNotice(when string) {
	if p.Configured && p.Profile.Automatic {
		ui.Text(when+"，OpenGV 会自动收集并尝试向本服务上报一次本机设备信息，供管理员查看。包括"+profileFields).
			Style(style.Width(style.Fill), style.MinWidth(0), style.NoShrink(true), style.FontSize(12), style.TextColor(colTxt2))
	}
	if p.Configured && strings.Contains(when, profileLogin) {
		ui.Text("登录后会向支持此功能的服务同步壁纸缩略图，仅供同账号设备预览，不截取桌面。").
			Style(style.Width(style.Fill), style.MinWidth(0), style.NoShrink(true), style.FontSize(12), style.TextColor(colTxt2))
	}
}

func (p *AccountPage) profileSharing() {
	s := &p.Profile
	if !p.Configured || s.Active == nil || !s.Active() || s.OnShare == nil {
		return
	}
	scope, when := "当前账户设备", profileLogin
	if p.Username == "" {
		g := &p.Desktop.Guest
		if !g.Enabled || g.Busy || g.DeviceID == "" {
			return
		}
		scope, when = "当前访客设备", profileGuest
	}
	ui.Column().Style(style.Width(style.Fill), style.Gap(6), style.Padding(8), style.Radius(5), style.Background(colField), style.Align(style.Stretch)).Children(func() {
		label := "手动更新设备信息"
		if s.Automatic {
			ui.Text(scope+" · 自动上报").Style(style.FontSize(14), style.FontWeight(style.Bold), style.TextColor(colTxt))
			p.profileNotice(when)
		} else {
			ui.Text("共享本机设备信息（可选）").Style(style.FontSize(14), style.FontWeight(style.Bold), style.TextColor(colTxt))
			ui.Text("仅在点击时收集，并发送给此服务的管理员，归入"+scope+"。内容包括"+profileFields+"不会自动更新。").Style(style.FontSize(12), style.TextColor(colTxt2), style.Width(style.Fill))
			label = "同意并共享本机设备信息"
			if strings.HasPrefix(s.Status, "已共享") {
				label = "重新共享本机设备信息"
			}
		}
		run := s.OnShare
		if p.Busy || s.Busy {
			run = nil
		}
		ui.Row().Style(style.Width(style.Fill)).Children(func() {
			accountButton(label, run, false)
		})
		if s.Status != "" {
			ui.Text(s.Status).Style(style.FontSize(12), style.TextColor(colTxt2), style.Width(style.Fill))
		}
	})
}
