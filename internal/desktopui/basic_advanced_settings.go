package desktopui

import (
	"fmt"

	"github.com/egoist/mygo/ui"
)

const (
	settingsAdvancedTab = 2
	openAdvancedLabel   = "查看高级设置"
	replayGuideLabel    = "重新查看使用引导"
	autoQualityHint     = "连接时会按设备和网络选择合适的画质，不用自己调。"
	hostQualityHint     = "本机偏好暂时读取不到，不会覆盖原设置。"
)

func (a *App) selectSettingsTab(tab int) {
	if a.SettingsTab == tab {
		return
	}
	if a.SettingsTab == settingsSecurityTab {
		a.hideAssistanceSecrets()
	}
	if a.keyEditor.open {
		a.closeKeyboardEdit()
	}
	a.SettingsTab = tab
	a.FirstUseAdvancedChanged(tab == settingsAdvancedTab)
}

func settingsAction(c *ui.Context, label string, action func()) {
	btn := ui.ButtonBase(c).Height(32).PaddingX(12).Shrink(0).Radius(6).Center().
		Background(colField).Border(1, colLine).Label(label).Disabled(action == nil)
	fg := colTxt3
	if action != nil {
		btn = btn.OnClick(action)
		fg = colTxt
	}
	btn.Children(func() { ui.Text(c, label).FontSize(12).TextColor(fg).NoWrap().PassThrough() })
}

// The summary is derived from committed preferences, never from advanced editor drafts.
func (a *App) basicQuality() (mode, note string) {
	switch {
	case a.StreamQualityUnavailable:
		return "沿用被控端画质", hostQualityHint
	case a.Settings.QualityKbps > 0:
		return "手动设置", fmt.Sprintf("已保存 %s Mbps · %d FPS，下次控制时优先使用。", sessionMbpsText(a.Settings.QualityKbps), a.Settings.Fps)
	default:
		return "自动推荐", autoQualityHint
	}
}

func (a *App) restoreQualityButton(c *ui.Context) {
	if a.StreamQualityUnavailable || a.Settings.QualityKbps == 0 {
		return
	}
	var run func()
	if a.OnFollowHostQuality != nil {
		run = a.followHostQuality
	}
	settingsAction(c, streamFollowLabel, run)
}

func (a *App) settingsGeneral(c *ui.Context) {
	settingsCard(c, func() {
		ui.Column(c.Key("basic-quality")).FillWidth().MinWidth(0).Padding(16, 8).Gap(9).AlignItems(ui.Stretch).Children(func() {
			mode, note := a.basicQuality()
			ui.Row(c).FillWidth().Wrap().Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "画质").FontSize(18).Bold().TextColor(colTxt)
				ui.Box(c).Height(24).Shrink(0).PaddingX(9).Radius(6).Center().Background(colBluePale).Children(func() {
					ui.Text(c, mode).FontSize(12).Bold().TextColor(colTxt).NoWrap()
				})
			})
			ui.Text(c, note).FillWidth().MinWidth(0).FontSize(13).TextColor(colTxt2)
			ui.Row(c).FillWidth().Wrap().Gap(8).Children(func() {
				settingsAction(c.Key("open-advanced"), openAdvancedLabel, func() { a.selectSettingsTab(settingsAdvancedTab) })
				a.restoreQualityButton(c.Key("restore-auto"))
			})
			if note := a.streamDraft.feedback; !a.StreamQualityUnavailable && note != "" {
				fg := colTxt2
				if a.streamDraft.failed {
					fg = colQualityError
				}
				ui.Text(c, note).FillWidth().FontSize(12).TextColor(fg)
			}
		})
	})
	if a.Updates.OnCheck != nil {
		space(c, 10)
		a.updateSettings(c.Key("basic-updates"))
	}
	space(c, 10)
	settingsCard(c, func() {
		ui.Column(c.Key("basic-guide")).FillWidth().MinWidth(0).Padding(14, 8).Gap(7).AlignItems(ui.Start).Children(func() {
			ui.Text(c, "使用引导").FontSize(15).Bold().TextColor(colTxt)
			note := "需要时再看，随时可以跳过。"
			run := a.ReplayFirstUseGuide
			if a.firstUseInterrupted() {
				note, run = "请先处理当前请求或结束会话，再重看引导。", nil
			}
			ui.Text(c, note).FillWidth().MinWidth(0).FontSize(12).TextColor(colTxt2)
			settingsAction(c.Key("replay"), replayGuideLabel, run)
		})
	})
}

func (a *App) settingsAdvanced(c *ui.Context) {
	a.FirstUseQualityTip(c.Key("quality-tip"))
	settingsCard(c, func() {
		a.streamQualitySettings(c.Key("stream-quality"))
		a.mediaSettings(c.Key("local-media"))
	})
}
