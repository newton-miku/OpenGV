package desktopui

import (
	"fmt"

	s "github.com/egoist/mygo/style"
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

func settingsAction(label string, run func()) {
	btn := ui.ButtonBase().Style(s.Height(32), s.Padding(0, 12, 0, 12), s.NoShrink(true), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.Background(colField), s.BorderWidth(1), s.BorderColor(colLine)).Label(label).Disabled(run == nil)
	fg := colTxt3
	if run != nil {
		btn = btn.OnClick(action(run))
		fg = colTxt
	}
	btn.Children(func() { ui.Text(label).Style(s.FontSize(12), s.TextColor(fg), s.NoWrap(true)).PassThrough(true) })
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

func (a *App) restoreQualityButton() {
	if a.StreamQualityUnavailable || a.Settings.QualityKbps == 0 {
		return
	}
	var run func()
	if a.OnFollowHostQuality != nil {
		run = a.followHostQuality
	}
	settingsAction(streamFollowLabel, run)
}

func (a *App) settingsGeneral() {
	settingsCard(func() {
		ui.Column().Key("basic-quality").Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(16, 8), s.Gap(9), s.Align(s.Stretch)).Children(func() {
			mode, note := a.basicQuality()
			ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(10), s.Align(s.Center)).Children(func() {
				ui.Text("画质").Style(s.FontSize(18), s.FontWeight(s.Bold), s.TextColor(colTxt))
				ui.Box().Style(s.Height(24), s.NoShrink(true), s.Padding(0, 9, 0, 9), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.Background(colBluePale)).Children(func() {
					ui.Text(mode).Style(s.FontSize(12), s.FontWeight(s.Bold), s.TextColor(colTxt), s.NoWrap(true))
				})
			})
			ui.Text(note).Style(s.Width(s.Fill), s.MinWidth(0), s.FontSize(13), s.TextColor(colTxt2))
			ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(8)).Children(func() {
				settingsAction(openAdvancedLabel, func() { a.selectSettingsTab(settingsAdvancedTab) })
				a.restoreQualityButton()
			})
			if note := a.streamDraft.feedback; !a.StreamQualityUnavailable && note != "" {
				fg := colTxt2
				if a.streamDraft.failed {
					fg = colQualityError
				}
				ui.Text(note).Style(s.Width(s.Fill), s.FontSize(12), s.TextColor(fg))
			}
		})
	})
	if a.Updates.OnCheck != nil {
		space(10)
		a.updateSettings()
	}
	space(10)
	settingsCard(func() {
		ui.Column().Key("basic-guide").Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(14, 8), s.Gap(7), s.Align(s.Start)).Children(func() {
			ui.Text("使用引导").Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(colTxt))
			note := "需要时再看，随时可以跳过。"
			run := a.ReplayFirstUseGuide
			if a.firstUseInterrupted() {
				note, run = "请先处理当前请求或结束会话，再重看引导。", nil
			}
			ui.Text(note).Style(s.Width(s.Fill), s.MinWidth(0), s.FontSize(12), s.TextColor(colTxt2))
			settingsAction(replayGuideLabel, run)
		})
	})
}

func (a *App) settingsAdvanced() {
	appSection(a.FirstUseQualityTip)
	settingsCard(func() {
		ui.DynamicOn(func() [2]bool {
			revision()
			return [2]bool{a.StreamQualityUnavailable, a.OnStreamQuality != nil}
		}, func(_ [2]bool) { a.streamQualitySettings() })
		appSection(a.mediaSettings)
	})
}
