package desktopui

import (
	"fmt"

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

func (u SoftwareUpdates) aboutRow(c *ui.Context) {
	label, run := "检查更新", u.OnCheck
	switch {
	case u.OnRestart != nil:
		label, run = "立即重启更新", u.OnRestart
	case u.OnDownload != nil || u.Busy && u.Progress >= 0:
		label, run = "下载更新", u.OnDownload
	}
	ui.Row(c).FillWidth().MinHeight(64).Shrink(0).Padding(10, 22).Gap(16).AlignItems(ui.Center).
		Background(colWhite).Radius(0, 0, 14, 14).Border(1, colLine).Children(func() {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(4).AlignItems(ui.Stretch).Children(func() {
			ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "软件更新").FontSize(14).Bold().TextColor(colTxt).NoWrap()
				if u.Latest != "" {
					ui.Box(c).Height(20).PaddingX(8).Radius(6).Center().Background(colBluePale).Children(func() {
						ui.Text(c, u.Latest).MaxWidth(160).SingleLine().Tooltip(u.Latest).FontSize(11).Bold().TextColor(colBlueD)
					})
				}
				if u.Progress >= 0 && u.Progress <= 100 {
					ui.Progress(c, float64(u.Progress)/100).Label("下载进度").Grow(1).MinWidth(0).
						Height(6).Radius(3).Background(colBluePale).TextColor(colBlueD)
					ui.Text(c, fmt.Sprintf("%d%%", u.Progress)).Width(36).TextAlign(ui.End).FontSize(12).TextColor(colTxt).NoWrap()
				}
			})
			if u.Status != "" {
				ui.Text(c.Key("status"), u.Status).Role(ui.RoleStatus).FontSize(12).TextColor(colTxt2)
			}
		})
		// Each operation owns its press, even if a download finishes mid-click.
		ui.PrimaryButton(c.Key(label), label).Size(108, 34).Radius(6).Padding(0).BorderWidth(0).
			FontSize(12).Background(colBlueD).TextColor(colWhite).Busy(u.Busy).Disabled(u.Busy).OnClick(run)
	})
}

func (a *App) updateSettings(c *ui.Context) {
	u := a.Updates
	settingsCard(c, func() {
		ui.Column(c).FillWidth().MinWidth(0).Padding(14, 8).Gap(7).AlignItems(ui.Start).Children(func() {
			if u.OnAutomatic != nil {
				const hint = "在后台自动检查并下载更新，不打断当前会话。退出 OpenGV 时安装。"
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(12).Children(func() {
					caption := ui.Text(c, "自动更新").FontSize(15).Bold().TextColor(colTxt)
					ui.Spacer(c)
					proposed := u.Automatic
					sw := ui.SwitchBase(c, &proposed).LabelledBy(caption).Description(hint).
						Disabled(u.Busy && !u.Automatic).OnChange(func() { u.OnAutomatic(proposed) })
					styleSettingsSwitch(c, sw, u.Automatic)
				})
				if u.SettingError != "" {
					ui.Text(c, u.SettingError).Role(ui.RoleStatus).FontSize(12).TextColor(colTxt)
				} else {
					ui.Text(c, hint).FillWidth().MinWidth(0).FontSize(12).TextColor(colTxt2)
				}
			} else {
				ui.Text(c, "软件更新").FontSize(15).Bold().TextColor(colTxt)
				ui.Text(c, "无法读取自动更新设置，仍可手动检查").FontSize(12).TextColor(colTxt2)
			}
			settingsAction(c.Key("about"), "查看版本与更新", func() { a.setNav(navAbout) })
		})
	})
}
