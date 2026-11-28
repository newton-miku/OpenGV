package desktopui

import (
	"strings"

	"github.com/egoist/mygo/ui"
)

// Presentation only: the action is supplied by the controller while a login
// or receiving guest lease is active. Rendering never triggers collection.
type ProfileShareControls struct {
	Busy    bool
	Status  string
	Active  func() bool // read-only; lease or login may expire between render and click
	OnShare func()
}

func (p *AccountPage) profileSharing(c *ui.Context) {
	s := &p.Profile
	if !p.Configured || s.Active == nil || !s.Active() || s.OnShare == nil {
		return
	}
	scope := "当前账户设备"
	if p.Username == "" {
		g := &p.Desktop.Guest
		if !g.Enabled || g.Busy || g.DeviceID == "" {
			return
		}
		scope = "当前访客设备"
	}
	ui.Column(c).FillWidth().Gap(6).Padding(8).Radius(5).Background(colField).AlignItems(ui.Stretch).Children(func() {
		ui.Text(c, "共享本机设备信息（可选）").FontSize(14).Bold().TextColor(colTxt)
		ui.Text(c, "仅在点击时收集，并发送给此服务的管理员，归入"+scope+"。内容包括设备类型、系统和版本、主板、CPU、显卡、物理内存、一个网卡 MAC 和 OpenGV 随机生成的本机 UUID。不会自动更新。").FontSize(12).TextColor(colTxt2).FillWidth()
		run := s.OnShare
		if p.Busy || s.Busy {
			run = nil
		}
		label := "同意并共享本机设备信息"
		if strings.HasPrefix(s.Status, "已共享") {
			label = "重新共享本机设备信息"
		}
		ui.Row(c).FillWidth().Children(func() { accountButton(c.Key("share-once"), label, run, false) })
		if s.Status != "" {
			ui.Text(c, s.Status).FontSize(12).TextColor(colTxt2).FillWidth()
		}
	})
}
