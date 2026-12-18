package desktopui

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (p *AccountPage) idPasswordSettings() {
	d := &p.Desktop
	if d.OnRotateIDPassword == nil {
		return
	}
	ui.Column().Style(style.Width(style.Fill), style.Padding(8), style.Gap(7), style.Background(colField), style.Radius(5), style.Align(style.Stretch)).Children(func() {
		ui.Text("设备 ID 连接验证").Style(style.FontSize(13), style.FontWeight(style.Bold), style.TextColor(colTxt))
		ui.Text("手输设备 ID 时，每次由本机同意，或验证本机的临时／永久设备密码。双方需登录。临时密码 10 分钟有效，成功使用后刷新。").Style(style.FontSize(12), style.TextColor(colTxt2), style.Width(style.Fill))
		appSection(func() {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8)).Children(func() {
				label := "●●●●●●●●●●"
				if d.IDTemporary == "" {
					label = "—"
				}
				if d.idShowTemporary {
					label = d.IDTemporary
				}
				ui.Text("临时设备密码").Style(style.FontSize(12), style.TextColor(colTxt2))
				ui.Text(label).Style(style.FontSize(15), style.FontWeight(style.Bold), style.TextColor(colTxt), style.Grow(1), style.SingleLine(true))
				eye := "显示设备密码"
				if d.idShowTemporary {
					eye = "隐藏设备密码"
				}
				var reveal, rotate func()
				if d.IDTemporary != "" && !d.IDPasswordBusy {
					reveal = func() { d.idShowTemporary = !d.idShowTemporary }
					rotate = d.OnRotateIDPassword
				}
				accountButton(eye, reveal, false)
				accountButton("刷新设备密码", rotate, false)
			})
			state := "永久设备密码尚未设置"
			if d.IDPermanent {
				state = "已设置永久设备密码"
			}
			ui.Text(state).Style(style.FontSize(12), style.TextColor(colTxt2))
		})

		password := accountInput(&d.idNewPermanent, "设置永久设备密码（至少 8 字节）", true, p.saveIDPassword)
		appSection(func() {
			ui.Row().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
				var save, clear func()
				if !d.IDPasswordBusy && d.OnSetIDPassword != nil {
					if password.Get() != "" {
						save = p.saveIDPassword
					}
					if d.IDPermanent {
						clear = func() { d.idNewPermanent = ""; d.OnSetIDPassword("") }
					}
				}
				accountButton("保存设备密码", save, true)
				accountButton("清除永久密码", clear, false)
			})
			if d.IDPasswordStatus != "" {
				ui.Text(d.IDPasswordStatus).Style(style.FontSize(12), style.TextColor(colTxt2), style.Width(style.Fill))
			}
		})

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
