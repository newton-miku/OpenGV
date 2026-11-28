package desktopui

import "github.com/egoist/mygo/ui"

func (p *AccountPage) idPasswordSettings(c *ui.Context) {
	d := &p.Desktop
	if d.OnRotateIDPassword == nil {
		return
	}
	ui.Column(c).FillWidth().Padding(8).Gap(7).Background(colField).Radius(5).AlignItems(ui.Stretch).Children(func() {
		ui.Text(c, "设备 ID 连接验证").FontSize(13).Bold().TextColor(colTxt)
		ui.Text(c, "手输设备 ID 时，每次由本机同意，或验证本机的临时／永久设备密码。双方需登录。临时密码 10 分钟有效，成功使用后刷新。").FontSize(12).TextColor(colTxt2).FillWidth()
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			label := "●●●●●●●●●●"
			if d.IDTemporary == "" {
				label = "—"
			}
			if d.idShowTemporary {
				label = d.IDTemporary
			}
			ui.Text(c, "临时设备密码").FontSize(12).TextColor(colTxt2)
			ui.Text(c, label).FontSize(15).Bold().TextColor(colTxt).Grow(1).SingleLine()
			eye := "显示设备密码"
			if d.idShowTemporary {
				eye = "隐藏设备密码"
			}
			var reveal, rotate func()
			if d.IDTemporary != "" && !d.IDPasswordBusy {
				reveal = func() { d.idShowTemporary = !d.idShowTemporary }
				rotate = d.OnRotateIDPassword
			}
			accountButton(c.Key("show-id-password"), eye, reveal, false)
			accountButton(c.Key("rotate-id-password"), "刷新设备密码", rotate, false)
		})
		state := "永久设备密码尚未设置"
		if d.IDPermanent {
			state = "已设置永久设备密码"
		}
		ui.Text(c, state).FontSize(12).TextColor(colTxt2)
		accountInput(c.Key("new-id-password"), &d.idNewPermanent, "设置永久设备密码（至少 12 字节）", true, func() { p.saveIDPassword() })
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			var save, clear func()
			if !d.IDPasswordBusy && d.OnSetIDPassword != nil {
				if d.idNewPermanent != "" {
					save = p.saveIDPassword
				}
				if d.IDPermanent {
					clear = func() { d.idNewPermanent = ""; d.OnSetIDPassword("") }
				}
			}
			accountButton(c.Key("save-id-password"), "保存设备密码", save, true)
			accountButton(c.Key("clear-id-password"), "清除永久密码", clear, false)
		})
		if d.IDPasswordStatus != "" {
			ui.Text(c, d.IDPasswordStatus).FontSize(12).TextColor(colTxt2).FillWidth()
		}
	})
}
func (p *AccountPage) saveIDPassword() {
	d := &p.Desktop
	if d.IDPasswordBusy || d.OnSetIDPassword == nil || d.idNewPermanent == "" {
		return
	}
	s := d.idNewPermanent
	d.idNewPermanent = ""
	d.OnSetIDPassword(s)
}
