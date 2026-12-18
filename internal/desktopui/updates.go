package desktopui

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// SoftwareUpdates is the controller's snapshot. A nil OnCheck hides updates
// in non-release builds. Only the controller commits changes to Automatic.
type SoftwareUpdates struct {
	Automatic    bool
	Busy         bool
	Status       string
	Latest       string
	SettingError string
	Progress     int // Download percentage, or -1 when there is no progress to show.
	OnCheck      func()
	OnDownload   func()
	OnRestart    func()
	OnAutomatic  func(bool)
}

func (u SoftwareUpdates) aboutRow() {
	label, run := "检查更新", u.OnCheck
	switch {
	case u.OnRestart != nil:
		label, run = "立即重启更新", u.OnRestart
	case u.OnDownload != nil || u.Busy && u.Progress >= 0:
		label, run = "下载更新", u.OnDownload
	}
	ui.Row().Style(s.Width(s.Fill), s.MinHeight(64), s.NoShrink(true), s.Padding(10, 22), s.Gap(16), s.Align(s.Center), s.Background(colWhite), s.BorderWidth(1), s.BorderColor(colLine), s.Radius(0, 0, 14, 14)).Children(func() {
		ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(4), s.Align(s.Stretch)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
				ui.Text("软件更新").Style(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(colTxt), s.NoWrap(true))
				if u.Latest != "" {
					ui.Box().Style(s.Height(20), s.Padding(0, 8, 0, 8), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.Background(colBluePale)).Children(func() {
						ui.Text(u.Latest).Style(s.MaxWidth(160), s.SingleLine(true), s.FontSize(11), s.FontWeight(s.Bold), s.TextColor(colBlueD)).Tooltip(u.Latest)
					})
				}
				if u.Progress >= 0 && u.Progress <= 100 {
					ui.ProgressBar(float64(u.Progress)/100).Label("下载进度").Style(s.Grow(1), s.MinWidth(0), s.Height(6), s.Radius(3), s.Background(colBluePale), s.TextColor(colBlueD))
					ui.Textf("%d%%", u.Progress).Style(s.Width(36), s.TextAlign(s.End), s.FontSize(12), s.TextColor(colTxt), s.NoWrap(true))
				}
			})
			if u.Status != "" {
				ui.Text(u.Status).Key("status").Role(ui.RoleStatus).Style(s.FontSize(12), s.TextColor(colTxt2))
			}
		})
		// Each operation owns its press, even if a download finishes mid-click.
		ui.PrimaryButton(label).Key(label).Style(s.Width(108), s.Height(34), s.Radius(6), s.Padding(0), s.BorderWidth(0), s.FontSize(12), s.Background(colBlueD), s.TextColor(colWhite)).Busy(u.Busy).Disabled(u.Busy).OnClick(action(run))
	})
}

func (a *App) updateSettings() {
	u := a.Updates
	settingsCard(func() {
		ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(14, 8), s.Gap(7), s.Align(s.Start)).Children(func() {
			if u.OnAutomatic != nil {
				const hint = "在后台自动检查并下载更新，不打断当前会话。退出 OpenGV 时安装。"
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(12)).Children(func() {
					caption := ui.Text("自动更新").Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(colTxt))
					ui.Spacer()
					proposed := ui.NewSignal(u.Automatic)
					sw := ui.SwitchBase(proposed).LabelledBy(caption).Description(hint).
						Disabled(u.Busy && !u.Automatic).OnChange(action(func() { u.OnAutomatic(proposed.Peek()) }))
					styleSettingsSwitch(sw, u.Automatic)
				})
				if u.SettingError != "" {
					ui.Text(u.SettingError).Role(ui.RoleStatus).Style(s.FontSize(12), s.TextColor(colTxt))
				} else {
					ui.Text(hint).Style(s.Width(s.Fill), s.MinWidth(0), s.FontSize(12), s.TextColor(colTxt2))
				}
			} else {
				ui.Text("软件更新").Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(colTxt))
				ui.Text("无法读取自动更新设置，仍可手动检查").Style(s.FontSize(12), s.TextColor(colTxt2))
			}
			settingsAction("查看版本与更新", func() { a.setNav(navAbout) })
		})
	})
}
