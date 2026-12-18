package desktopui

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	stillPacingTitle  = "静态画面省流"
	stillPacingHint   = "本机被控时少发重复画面。新版本局域网直连还会合并持续的小块变化。操作键鼠时恢复，不改变最高帧率。需硬件编码支持，下次连接生效。"
	decodeTitle       = "优先硬件解码"
	decodeHint        = "预览 · 本机观看远端画面时，下次会话优先尝试硬件解码；失败时自动回退到兼容解码。"
	displayCheckTitle = "显示输出检查"
	displayOpenTitle  = "打开 Windows 显示设置"
	displayIdleHint   = "仅查看本机的显示输出，不更改系统设置。"
)

// changeMediaPreferences commits the pair only after the local host saves it.
// Keep save errors separate from the host's override/read-error note.
func (a *App) changeMediaPreferences(still, hardware bool) {
	oldStill, oldHardware := a.Settings.StillPacing, a.Settings.PreferHardwareDecode
	if a.OnMediaPreferences == nil || (still == oldStill && hardware == oldHardware) ||
		(a.MediaStillLocked && still != oldStill) || (a.MediaDecodeLocked && hardware != oldHardware) {
		return
	}
	if err := a.OnMediaPreferences(still, hardware); err != nil {
		a.mediaPreferenceError = "保存失败，已保留原设置：" + err.Error()
		return
	}
	a.Settings.StillPacing, a.Settings.PreferHardwareDecode = still, hardware
	a.mediaPreferenceError = ""
}

func (a *App) mediaSettings() {
	var setStill, setDecode func(bool)
	if a.OnMediaPreferences != nil {
		if !a.MediaStillLocked {
			setStill = func(on bool) { a.changeMediaPreferences(on, a.Settings.PreferHardwareDecode) }
		}
		if !a.MediaDecodeLocked {
			setDecode = func(on bool) { a.changeMediaPreferences(a.Settings.StillPacing, on) }
		}
	}
	settingsDivider()
	mediaPreferenceRow(iconMonitor, stillPacingTitle, stillPacingHint, &a.Settings.StillPacing, setStill)
	settingsDivider()
	mediaPreferenceRow(iconWatch, decodeTitle, decodeHint, &a.Settings.PreferHardwareDecode, setDecode)
	if a.MediaNote != "" || a.mediaPreferenceError != "" {
		ui.Column().Key("notes").Style(s.Width(s.Fill), s.Align(s.Stretch), s.Padding(6, 8, 10, 8), s.Gap(4)).Children(func() {
			if a.MediaNote != "" {
				ui.Text(a.MediaNote).Style(s.FontSize(10), s.TextColor(colTxt2))
			}
			if a.mediaPreferenceError != "" {
				ui.Text(a.mediaPreferenceError).Style(s.FontSize(10), s.TextColor(colTxt))
			}
		})
	}
	settingsDivider()
	ui.Column().Key("display").Style(s.Width(s.Fill), s.Padding(12, 8), s.Gap(6), s.Align(s.Stretch)).Children(func() {
		ui.Text("本机显示输出").Style(s.FontSize(11), s.TextColor(colTxt))
		result := a.DisplayCheck
		if result == "" {
			result = displayIdleHint
		}
		ui.Text(result).Style(s.FontSize(10), s.TextColor(colTxt2))
		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(8)).Children(func() {
			mediaDisplayButton(displayCheckTitle, a.OnCheckDisplays)
			mediaDisplayButton(displayOpenTitle, a.OnOpenDisplaySettings)
		})
	})
}

func mediaPreferenceRow(icon *ui.SVG, title, hint string, effective *bool, request func(bool)) {
	ui.Row().Style(s.Width(s.Fill), s.MinHeight(64), s.Padding(10, 8), s.Gap(14), s.Align(s.Center)).Children(func() {
		chromeIcon(icon, 24, colTxt)
		var caption, detail ui.Element
		ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(3), s.Align(s.Stretch)).Children(func() {
			caption = ui.Text(title).Style(s.FontSize(11), s.TextColor(colTxt))
			detail = ui.Text(hint).Style(s.FontSize(10), s.TextColor(colTxt2))
		})
		stateLabel := ui.Box().Style(s.NoShrink(true))
		// SwitchBase handles the caption, keyboard and pointer. Bind a proposal,
		// not the committed setting, so a failed save never appears as enabled.
		proposed := ui.NewSignal(*effective)
		sw := ui.SwitchBase(proposed).Disabled(request == nil).LabelledBy(caption).DescribedBy(detail)
		if request != nil {
			sw.OnChange(action(func() {
				request(proposed.Peek())
				proposed.Set(*effective)
			}))
		}
		stateLabel.Children(func() {
			state := "关"
			if *effective {
				state = "开"
			}
			ui.Text(state).Style(s.FontSize(10), s.TextColor(colTxt2), s.NoWrap(true))
		})
		styleSettingsSwitch(sw, *effective)
	})
}

func mediaDisplayButton(label string, run func()) {
	fg := colTxt
	if run == nil {
		fg = colTxt3
	}
	ui.ButtonBase().Style(s.Height(30), s.Padding(0, 12, 0, 12), s.NoShrink(true), s.Radius(6), s.Background(colField), s.BorderWidth(1), s.BorderColor(colLine), s.Align(s.Center), s.Justify(s.Center)).Label(label).Disabled(run == nil).OnClick(action(run)).Children(func() {
		ui.Text(label).Style(s.FontSize(10), s.TextColor(fg), s.NoWrap(true)).PassThrough(true)
	})
}
