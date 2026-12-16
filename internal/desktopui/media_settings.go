package desktopui

import "github.com/egoist/mygo/ui"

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

func (a *App) mediaSettings(c *ui.Context) {
	var setStill, setDecode func(bool)
	if a.OnMediaPreferences != nil {
		if !a.MediaStillLocked {
			setStill = func(on bool) { a.changeMediaPreferences(on, a.Settings.PreferHardwareDecode) }
		}
		if !a.MediaDecodeLocked {
			setDecode = func(on bool) { a.changeMediaPreferences(a.Settings.StillPacing, on) }
		}
	}
	settingsDivider(c)
	mediaPreferenceRow(c.Key("still"), iconMonitor, stillPacingTitle, stillPacingHint, &a.Settings.StillPacing, setStill)
	settingsDivider(c)
	mediaPreferenceRow(c.Key("decode"), iconWatch, decodeTitle, decodeHint, &a.Settings.PreferHardwareDecode, setDecode)
	if a.MediaNote != "" || a.mediaPreferenceError != "" {
		ui.Column(c.Key("notes")).FillWidth().AlignItems(ui.Stretch).Padding(6, 8, 10, 8).Gap(4).Children(func() {
			if a.MediaNote != "" {
				ui.Text(c, a.MediaNote).FontSize(10).TextColor(colTxt2)
			}
			if a.mediaPreferenceError != "" {
				ui.Text(c, a.mediaPreferenceError).FontSize(10).TextColor(colTxt)
			}
		})
	}
	settingsDivider(c)
	ui.Column(c.Key("display")).FillWidth().Padding(12, 8).Gap(6).AlignItems(ui.Stretch).Children(func() {
		ui.Text(c, "本机显示输出").FontSize(11).TextColor(colTxt)
		result := a.DisplayCheck
		if result == "" {
			result = displayIdleHint
		}
		ui.Text(c, result).FontSize(10).TextColor(colTxt2)
		ui.Row(c).FillWidth().Wrap().Gap(8).Children(func() {
			mediaDisplayButton(c.Key("check"), displayCheckTitle, a.OnCheckDisplays)
			mediaDisplayButton(c.Key("open"), displayOpenTitle, a.OnOpenDisplaySettings)
		})
	})
}

func mediaPreferenceRow(c *ui.Context, icon *ui.SVG, title, hint string, effective *bool, request func(bool)) {
	ui.Row(c).FillWidth().MinHeight(64).Padding(10, 8).Gap(14).AlignItems(ui.Center).Children(func() {
		chromeIcon(c, icon, 24, colTxt)
		var caption, detail ui.Element
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(3).AlignItems(ui.Stretch).Children(func() {
			caption = ui.Text(c, title).FontSize(11).TextColor(colTxt)
			detail = ui.Text(c, hint).FontSize(10).TextColor(colTxt2)
		})
		stateLabel := ui.Box(c).Shrink(0)
		// SwitchBase handles the caption, keyboard and pointer. Bind a proposal,
		// not the committed setting, so a failed save never appears as enabled.
		proposed := *effective
		sw := ui.SwitchBase(c, &proposed).Disabled(request == nil).LabelledBy(caption).DescribedBy(detail)
		if sw.Changed() && request != nil {
			request(proposed)
		}
		stateLabel.Children(func() {
			state := "关"
			if *effective {
				state = "开"
			}
			ui.Text(c, state).FontSize(10).TextColor(colTxt2).NoWrap()
		})
		styleSettingsSwitch(c, sw.Checked(*effective), *effective)
	})
}

func mediaDisplayButton(c *ui.Context, label string, action func()) {
	fg := colTxt
	if action == nil {
		fg = colTxt3
	}
	ui.ButtonBase(c).Height(30).PaddingX(12).Shrink(0).Radius(6).Background(colField).Border(1, colLine).
		Center().Label(label).Disabled(action == nil).OnClick(action).Children(func() {
		ui.Text(c, label).FontSize(10).TextColor(fg).NoWrap().PassThrough()
	})
}
