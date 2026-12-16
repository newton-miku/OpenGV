package desktopui

import (
	"fmt"

	"github.com/egoist/mygo/ui"
)

// sessionScale selects how the remote frame maps onto the session canvas.
// Scaling is a local option: it never sends anything to the peer.
type sessionScale int8

const (
	sessionScaleFit      sessionScale = iota // 等比适应窗口（Contain）
	sessionScaleFill                         // 等比填满窗口（Cover）
	sessionScaleStretch                      // 拉伸填满窗口（FillBox）
	sessionScaleOriginal                     // 原始大小（NaturalSize，1:1 居中）
)

var sessionScaleLabels = []string{"等比适应", "等比填满", "拉伸", "原始"}

// Keep rendering and pointer projection on the same scaling mode.
func (s *Session) setVideoScale(mode sessionScale) {
	if mode != s.videoScale {
		s.ResetInput()
	}
	s.videoScale = mode
}

// videoFit maps the scaling mode onto the MyGo image fit.
func (s *Session) videoFit() ui.Fit {
	switch s.videoScale {
	case sessionScaleFill:
		return ui.Cover
	case sessionScaleStretch:
		return ui.FillBox
	case sessionScaleOriginal:
		return ui.NaturalSize
	default:
		return ui.Contain
	}
}

// sessionQualityMode is a one-click picture preset covering bitrate, frame
// rate and color depth together, as the uu remote-control options dialog.
type sessionQualityMode struct {
	label     string
	kbps      int32
	fps       int32
	color     uint32
	minWidth  int
	minHeight int
}

var sessionQualityModes = []sessionQualityMode{
	{label: "省流", kbps: 2000, fps: 30, color: 0},
	{label: "高清", kbps: 8000, fps: 60, color: 0},
	{label: "超清", kbps: 14000, fps: 60, color: 0},
	{label: "原画", kbps: 30000, fps: 60, color: 0},
	{label: "4K60", kbps: 40000, fps: 60, minWidth: fourKWidth, minHeight: fourKHeight},
	{label: "4K120", kbps: 60000, fps: 120, minWidth: fourKWidth, minHeight: fourKHeight},
	{label: "4K144", kbps: 60480, fps: 144, minWidth: fourKWidth, minHeight: fourKHeight},
	{label: "4K240", kbps: 80000, fps: 240, minWidth: fourKWidth, minHeight: fourKHeight},
}

// chipDetail states a tier's budget and cadence below its name, so a 4K240
// preset never looks like a bare label with hidden settings.
func (mode sessionQualityMode) chipDetail() string {
	return fmt.Sprintf("%s Mbps · %d fps", sessionMbpsText(mode.kbps), mode.fps)
}

// qualityDraftMode matches the panel drafts against a preset, or returns
// len(sessionQualityModes) when the combination is custom.
func (s *Session) qualityDraftMode() int {
	kbps, ok := sessionQualityKbps(s.qualityMbps)
	if !ok {
		return len(sessionQualityModes)
	}
	for i, mode := range sessionQualityModes {
		if kbps == mode.kbps && s.qualityDraftFPS == mode.fps && s.qualityDraftColor == mode.color {
			return i
		}
	}
	return len(sessionQualityModes)
}

// Opening and cancelling the dialog must not change the stream. Seed from the user's
// last request instead of an encoder target that may have been clamped.
func (s *Session) openOptionsPanel() {
	kbps, fps := s.qualityRequestBase()
	s.qualityMbps = sessionMbpsText(kbps)
	s.qualityDraftFPS, s.qualityDraftColor = fps, s.QualityColor
	s.qualityDraftEdited = false
	s.ResetInput()
	s.qualityOpen = true
	s.menuOpen, s.open, s.displayMenu = false, false, false
}

func (s *Session) closeOptionsPanel() { s.qualityOpen = false }

func (s *Session) applyOptionsPanel() {
	if !s.qualityOpen || !s.qualityDraftEdited {
		return
	}
	kbps, valid := sessionQualityKbps(s.qualityMbps)
	if valid && s.requestPicture(kbps, s.qualityDraftFPS, s.qualityDraftColor) {
		s.closeOptionsPanel()
	}
}

const (
	optionsSummary = iota
	optionsPicture
	optionsMouse
	optionsDisplay
	optionsPrivacy
	optionsSession
)

var optionsTabs = [...]string{"概览", "画质", "鼠标", "显示", "隐私", "会话"}

type optionsDialog struct {
	tab          int
	scroll       [len(optionsTabs)]ui.ScrollState
	restoreAuto  bool
	autoFailed   bool
	policyFailed bool
}

// Keep the tab strip and the footer outside the scroller. Use equal targets
// rather than shrinking the last tab when the window gets narrow.
func optionsTabStrip(c *ui.Context, selected *int) {
	tabs := ui.TabsBase(c.Key("options-tabs"), selected, len(optionsTabs))
	tabs.List.Grow(1).Basis(0).MinWidth(0).Gap(3).Children(func() {
		for i, label := range optionsTabs {
			tab := tabs.Tab(i).Grow(1).Basis(0).MinWidth(0).Height(30).Center().Radius(5)
			fg := colTxt2
			if i == *selected {
				tab.Background(colBluePale)
				fg = colBlueD
			} else if tab.Hovered() {
				tab.Background(colField)
			}
			tab.Children(func() { ui.Text(c, label).FontSize(13).TextColor(fg).NoWrap() })
		}
	})
}

// optionsPanel is the in-session 远控选项 dialog. It overlays the canvas so
// the remote preview stays live behind it.
func (s *Session) optionsPanel(c *ui.Context) {
	if !s.qualityOpen {
		return
	}
	// Use MyGo's modal stack so Escape, focus traversal and backdrop
	// dismissal stay local even when the title bar is temporarily recalled.
	ui.DialogBase(c.Key("options-dialog"), &s.qualityOpen, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, .32))
		panel.Label("远控选项").Width(520).MaxWidthPercent(96).MaxHeightPercent(96).Radius(8).
			Background(colWhite).Border(1, colLine).Clip()
		// Only a new dialog starts on the summary. Live readings must not
		// change the active page, its scroll position or an explicit choice.
		d := ui.Local(panel, "options", func() optionsDialog { return optionsDialog{} })
		if d.tab == optionsSummary {
			panel.Height(284)
		} else {
			panel.Height(510)
		}
		ui.Column(c).Fill().Padding(6, 12).Gap(4).Children(func() {
			ui.Row(c).FillWidth().Shrink(0).Gap(12).AlignItems(ui.Center).Children(func() {
				if w, _ := c.Size(); w >= 330 {
					ui.Text(c, "远控选项").FontSize(16).Bold().TextColor(colTxt).Shrink(0)
				}
				optionsTabStrip(c, &d.tab)
			})
			if d.tab == optionsSummary {
				s.basicOptionsSummary(c, d)
				ui.Row(c).FillWidth().Shrink(0).Justify(ui.End).Children(func() {
					settingsAction(c.Key("options-disclosure"), "高级设置", func() { d.tab = optionsPicture })
					ui.Spacer(c)
					settingsAction(c.Key("close-options"), "关闭选项", s.closeOptionsPanel)
				})
				return
			}
			body := ui.Scroll(c.Key(optionsTabs[d.tab])).TrackScroll(&d.scroll[d.tab]).
				FillWidth().Grow(1).MinHeight(0).KeepScrollbars(true)
			body.PaddingRight(12).Gap(4).Children(func() {
				switch d.tab {
				case optionsPicture:
					s.optionsQualitySection(c, d)
				case optionsMouse:
					s.optionsInputSection(c)
				case optionsDisplay:
					s.optionsDisplaySection(c)
				case optionsPrivacy:
					s.optionsPrivacySection(c)
				case optionsSession:
					s.optionsSessionSection(c)
					settingsAction(c.Key("connection-details"), "连接信息与诊断", func() {
						s.closeOptionsPanel()
						s.openConnectionInfo()
					})
				}
			})
			ui.Box(c).FillWidth().Height(1).Shrink(0).Background(colLine)
			s.optionsFooter(c, d)
		})
	})
}

func (s *Session) basicOptionsSummary(c *ui.Context, d *optionsDialog) {
	mode, current, note := s.qualitySummary()
	// At high content zoom, scroll the card too rather than squeezing the
	// feedback and Close out of the client area.
	w, h := c.Size()
	pin := w >= 330 && h >= 220
	if pin {
		optionsReading(c, mode, current)
	}
	body := ui.Scroll(c.Key("simple-options")).TrackScroll(&d.scroll[optionsSummary]).FillWidth().Grow(1).MinHeight(0).KeepScrollbars(true)
	body.PaddingX(12).Gap(6).Children(func() {
		if !pin {
			optionsReading(c, mode, current)
		}
		automatic := s.QualityAutomatic && !s.Ended && !s.ViewOnly
		canChoose := automatic && s.QualityControl && s.hasExtendedQuality() && s.OnAutomaticQuality != nil
		if automatic && s.QualityAutoReason != "" && !canChoose {
			ui.Text(c, "根据设备和网络自动选择画质，通常无需手动调整。").FontSize(13).TextColor(colTxt)
		}
		ui.Text(c, note).FontSize(13).TextColor(colTxt2).FillWidth()
		if canChoose {
			s.optionsPolicy(c, d)
		}
		if !s.ViewOnly && !s.Ended && s.OnCaptureMouse != nil {
			ui.Text(c, "鼠标："+mousePolicies[s.mouse.policy]+"  ·  输入法：远端").FontSize(12).TextColor(colTxt2)
		}
		if !s.Ended && s.QualityBusy {
			ui.Text(c, "正在等待对方确认。").FontSize(12).TextColor(colTxt2)
		}
		if !s.Ended && s.QualityNotice != "" {
			ui.Text(c, s.QualityNotice).FontSize(12).TextColor(colTxt).FillWidth()
		}
	})
}

// Like the title-bar shortcut, this changes only the next automatic
// decision. Never convert a pending manual edit into a policy change.
func (s *Session) optionsPolicy(c *ui.Context, d *optionsDialog) {
	var labels [len(sessionAdaptationPolicies)]string
	current := 0
	for i, p := range sessionAdaptationPolicies {
		labels[i] = p.label
		if p.policy == s.AdaptationPolicy || s.AdaptationPolicy == "" && p.policy == "Balanced" {
			current = i
		}
	}
	note := "仅本次会话生效"
	if s.qualityDraftEdited {
		note = "手动画质尚未应用"
	}
	sessOptionsHeader(c, "自动调节偏好", note)
	optionsModes(c, "自动调节偏好", labels[:], current, !s.canRestoreAuto() || s.qualityDraftEdited, func(i int) {
		if i != current && s.QualityAutomatic && !s.qualityDraftEdited && s.canRestoreAuto() {
			d.policyFailed = !s.OnAutomaticQuality(sessionAdaptationPolicies[i].policy)
		}
	})
	if d.policyFailed {
		ui.Text(c, "偏好未更新，请重试").FontSize(12).TextColor(colQualityError)
	}
}

func optionsReading(c *ui.Context, mode, current string) {
	ui.Column(c).FillWidth().Shrink(0).Padding(8, 12).Gap(5).Radius(6).Background(colField).Children(func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Children(func() {
			ui.Text(c, "当前画质").FontSize(13).TextColor(colTxt2)
			ui.Spacer(c)
			ui.Text(c, "画质模式："+mode).FontSize(13).Bold().TextColor(colTxt).
				Padding(2, 8).Radius(4).Background(colBluePale)
		})
		ui.Text(c, current).FontSize(16).Bold().TextColor(colTxt).FillWidth()
	})
}

func sessOptionsHeader(c *ui.Context, title, note string) {
	ui.Box(c).FillWidth().Height(2).Shrink(0)
	ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
		ui.Text(c, title).FontSize(12).Bold().TextColor(colTxt).Shrink(0)
		ui.Spacer(c)
		if note != "" {
			ui.Text(c, note).FontSize(11).TextColor(colTxt2).NoWrap()
		}
	})
}

func sessOptionsNote(c *ui.Context, text string) {
	ui.Text(c, text).FontSize(11).TextColor(colTxt2).FillWidth()
}

func sessOptionsSwitch(c *ui.Context, label string, on *bool, disabled bool, applied func()) ui.Element {
	var sw ui.Element
	ui.Row(c).FillWidth().Height(30).AlignItems(ui.Center).Children(func() {
		caption := ui.Text(c, label).FontSize(11).TextColor(colTxt2).Shrink(0)
		ui.Spacer(c)
		sw = ui.Switch(c, on).LabelledBy(caption).Disabled(disabled)
		if !disabled && sw.Changed() {
			applied()
		}
	})
	return sw
}

func (s *Session) canRestoreAuto() bool {
	return s.canEditQuality() && s.hasExtendedQuality() && s.OnAutomaticQuality != nil
}

func (s *Session) optionsQualitySection(c *ui.Context, d *optionsDialog) {
	enabled := s.canEditQuality()
	extended := s.hasExtendedQuality()
	automatic := !s.qualityDraftEdited && (s.QualityAutomatic || d.restoreAuto)
	manual := !automatic && (s.qualityDraftEdited || s.QualityDesiredKbps > 0)
	sel := s.qualityDraftMode()
	ui.Column(c.Key("picture")).FillWidth().Padding(0, 0, 8, 0).Gap(5).AlignItems(ui.Stretch).Children(func() {
		hint := "应用后由被控端确认。"
		switch {
		case s.Ended:
			hint = "会话已结束，画质控件已停用。"
		case s.ViewOnly:
			hint = "观看模式不发送画质请求。"
		case s.QualityAutomatic:
			hint = "应用手动画质会退出自动推荐。"
		case automatic:
			hint = "应用后按设备和网络自动推荐。"
		case extended && s.OnAutomaticQuality == nil:
			hint = "本次会话不支持自动推荐。"
		case !manual:
			hint = "当前跟随被控端。"
		case extended && sel == len(sessionQualityModes):
			hint = "自定义组合 · 应用后由被控端确认。"
		}
		ui.Row(c).FillWidth().Wrap().Gap(5).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "画质模式").FontSize(12).Bold().TextColor(colTxt).NoWrap()
			qualityChip(c, "自动", automatic, s.canRestoreAuto(), func() {
				d.restoreAuto, s.qualityDraftEdited = true, false
			})
			qualityChip(c, "手动", manual, enabled, func() { s.qualityDraftEdited = true })
			ui.Text(c, hint).FontSize(11).TextColor(colTxt2)
		})
		if !s.Ended && !s.ViewOnly && !extended {
			if !s.QualityControl || s.OnQuality == nil {
				sessOptionsNote(c, "当前会话未协商远端画质调节。")
			} else {
				sessOptionsNote(c, "旧版被控端仅支持码率；应用时不发送帧率或色彩。")
			}
		}
		if s.QualitySettings {
			// Let the longest two-line tier (4K144) keep its full caption at high zoom.
			ui.Row(c).FillWidth().Wrap().Gap(5).Children(func() {
				for i, mode := range sessionQualityModes {
					ui.Column(c.Key(mode.label)).MinWidth(97).Grow(1).Children(func() {
						qualityTierChip(c, mode.label, mode.chipDetail(), manual && sel == i, enabled && extended && s.modeSupported(mode), func() {
							s.qualityMbps, s.qualityDraftFPS, s.qualityDraftColor = sessionMbpsText(mode.kbps), mode.fps, mode.color
							s.qualityDraftEdited = true
						})
					})
				}
			})
		}
		draftKbps, valid := sessionQualityKbps(s.qualityMbps)
		ui.Row(c).FillWidth().Wrap().Gap(5).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "码率").FontSize(11).TextColor(colTxt2).NoWrap()
			for _, p := range sessionQualityPresets {
				qualityChip(c, p.label+" "+p.detail, manual && valid && draftKbps == p.kbps, enabled, func() { s.qualityMbps, s.qualityDraftEdited = sessionMbpsText(p.kbps), true })
			}
			ui.Row(c).Shrink(0).Gap(5).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "自定义").FontSize(11).TextColor(colTxt2).NoWrap()
				s.optionsMbpsField(c, manual)
				ui.Text(c, "Mbps").FontSize(11).TextColor(colTxt2).NoWrap()
			})
		})
		if enabled && manual && !valid {
			ui.Text(c, qualityInputError).FontSize(11).TextColor(colQualityError)
		} else {
			sessOptionsNote(c, qualityInputHint)
		}
		ui.Text(c, "帧率").FontSize(11).TextColor(colTxt2)
		columns := 4
		if w, _ := c.Size(); w < 360 {
			columns = 2 // "跟随被控端" needs room for all five characters.
		}
		ui.Grid(c).Columns(columns).Gap(5).Children(func() {
			for _, rate := range sessionFrameRates {
				qualityChip(c, rate.label, manual && s.qualityDraftFPS == rate.fps, enabled && extended && s.fpsSupported(rate.fps), func() { s.qualityDraftFPS, s.qualityDraftEdited = rate.fps, true })
			}
		})
		if s.QualitySettings {
			ui.Text(c, "色彩").FontSize(11).TextColor(colTxt2)
			ui.Row(c).FillWidth().Wrap().Gap(5).Children(func() {
				for _, mode := range sessionColors {
					qualityChip(c, mode.label+" · "+mode.detail, manual && s.qualityDraftColor == mode.color, enabled && extended, func() { s.qualityDraftColor, s.qualityDraftEdited = mode.color, true })
				}
			})
			if manual && s.qualityDraftColor != 0 {
				sessOptionsNote(c, "当前采集与编码为 8 位 NV12；被控端未启用真彩/HDR 时会自动回落到常规色彩。")
			}
			if note := s.qualityCeilingNote(); note != "" {
				sessOptionsNote(c, note)
			}
		}
		// Changing telemetry and notices must not push an active editor away.
		requested, target, received, relay := s.qualityReadings()
		ui.Column(c.Key("telemetry")).FillWidth().Padding(6, 9).Gap(3).Radius(6).Background(colField).AlignItems(ui.Stretch).Children(func() {
			if s.Preview {
				ui.Text(c, "演示读数（合成）").FontSize(10).Bold().TextColor(colTxt2)
			}
			ui.Row(c).FillWidth().Wrap().Gap(6).Children(func() {
				reading := func(text string, color ui.Color) {
					ui.Text(c, text).Basis(220).MinWidth(0).Grow(1).FontSize(12).TextColor(color)
				}
				reading("期望设置："+requested, colTxt2)
				reading("编码目标："+target, colTxt)
				reading("实测接收："+received, colTxt)
				if relay != "" {
					reading(relayCapLabel+"："+relay, colBlueD)
				}
			})
		})
		if s.QualityBusy {
			sessOptionsNote(c, "正在调整画质，请稍候…")
		}
		if s.QualityNotice != "" {
			sessOptionsNote(c, s.QualityNotice)
		}
	})
}

func (s *Session) optionsMbpsField(c *ui.Context, manual bool) {
	// Validate only a manual value, not a recommendation or an empty
	// follow-host field. Direct typing still starts a manual draft.
	field := qualityMbpsInput(c, &s.qualityMbps, manual && s.canEditQuality())
	// A background recommendation can be awaiting an ACK mid-keystroke.
	// Keep the draft editable, but leave Apply gated by canEditQuality.
	if s.canDraftQuality() && (!s.QualityBusy || s.qualityDraftEdited || field.Focused()) {
		field.Disabled(false).ReadOnly(false)
		if field.Changed() {
			s.qualityDraftEdited = true
		}
	}
	// Reflow can move an active editor below the fold. Reveal it on resize
	// only if it was visible; don't fight a user scrolling to other options.
	w, h := c.Size()
	size := [2]float32{w, h}
	last := ui.Local(field, "viewport", func() [2]float32 { return size })
	if *last != size && field.Focused() && field.InView() {
		field.ScrollIntoView()
	}
	*last = size
}

func (s *Session) optionsDisplaySection(c *ui.Context) {
	sessOptionsHeader(c, "画面缩放", "立即生效 · 仅本机")
	optionsModes(c, "画面缩放", sessionScaleLabels, int(s.videoScale), false, func(i int) {
		s.setVideoScale(sessionScale(i))
	})
	full := s.IsFullscreen != nil && s.IsFullscreen()
	sessOptionsSwitch(c, "全屏", &full, s.OnFullscreen == nil, func() {
		if s.OnFullscreen != nil {
			s.OnFullscreen()
		}
	})
	bar := !s.controlBarHidden
	sessOptionsSwitch(c, "窗口模式显示标题栏", &bar, false, func() {
		s.ToggleControlBar()
	})
	stats := s.ShowStats
	sessOptionsSwitch(c, "显示网络状态", &stats, false, func() {
		s.setStatsVisible(stats)
	})
}

func optionsModes(c *ui.Context, title string, labels []string, sel int, disabled bool, choose func(int)) ui.Element {
	// Segmented.Changed misses a click on the checked mode. Keep the same
	// radio group and layout, but handle activation on each segment.
	modes := ui.SegmentedBase(c, &sel, len(labels))
	theme := c.Theme()
	inset, active := theme.Space(.5), theme.Background
	if theme.Dark {
		active = theme.SurfacePressed
	}
	var selected ui.Element
	track := modes.Track.Label(title).Disabled(disabled).Wrap().AlignItems(ui.Stretch).Padding(inset).Gap(inset).
		Radius(theme.Radius).Background(theme.Surface).Border(1, theme.Border)
	track.Children(func() {
		for i, label := range labels {
			mode := modes.Segment(i).MinWidth(56).Padding(5, 2).
				Radius(max(0, theme.Radius-inset)).TextColor(theme.Text)
			switch {
			case i == sel:
				selected = mode.Background(active).Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, .12))
			case mode.Pressed():
				mode.Background(theme.SurfacePressed)
			case mode.Hovered():
				mode.Background(theme.SurfaceHover)
			}
			mode.Children(func() { ui.Text(c, label).FontSize(13).SingleLine() })
			if !disabled && mode.Clicked() {
				choose(i)
			}
		}
	}).FillEqually()
	return selected
}

func (s *Session) optionsMouseModes(c *ui.Context) {
	sessOptionsHeader(c, "鼠标模式", "输入法由远端处理")
	disabled := s.OnCaptureMouse == nil || s.ViewOnly || s.Ended
	selected := optionsModes(c, "鼠标模式", mousePolicies, int(s.mouse.policy), disabled, func(i int) {
		s.setMousePolicy(mousePolicy(i))
	})
	switch {
	case disabled:
		sessOptionsNote(c, "当前会话不可控制鼠标")
	case s.mouse.policy == mouseDesktop:
		sessOptionsNote(c, "始终使用桌面指针，适合办公和需要点击定位的游戏。")
	case s.mouse.fallback:
		hint := "鼠标捕获失败，已恢复桌面指针。重选「" + mousePolicies[s.mouse.policy] + "」并关闭选项，再单击画面重试。"
		selected.Description(hint)
		sessOptionsNote(c, hint)
	case s.mouse.policy == mouseGame:
		sessOptionsNote(c, "单击画面捕获相对移动，按 Shift + Esc 释放鼠标。")
	case !s.mouse.supported:
		sessOptionsNote(c, "对端未提供视角状态，默认使用桌面指针。可手动选游戏。")
	default:
		sessOptionsNote(c, "跟随远端锁定与释放指针。游戏中按 Shift + Esc 可临时释放。")
	}
}

func (s *Session) optionsInputSection(c *ui.Context) {
	s.optionsMouseModes(c)
	setSync := s.OnClipboardSync
	note := "仅本次会话 · 双向同步新复制的文本"
	var limit string
	switch {
	case s.Ended:
		setSync, note = nil, "会话已结束，剪贴板同步已停用。"
	case s.ViewOnly:
		setSync, note = nil, "观看模式不支持剪贴板同步。"
	case setSync == nil:
		note = "本次会话的剪贴板同步未开放或受限。"
	case s.ClipboardLimit == 1<<20:
		limit = "1 MiB"
	case s.ClipboardLimit >= 1024:
		limit = fmt.Sprintf("%d KiB", s.ClipboardLimit/1024)
	}
	clip := setSync != nil && s.ClipboardSyncOn
	sw := sessOptionsSwitch(c, "剪贴板同步", &clip, setSync == nil, func() {
		s.ClipboardSyncOn, s.ClipboardOverLimit = clip, false
		setSync(clip)
	})
	if limit != "" {
		note = "仅同步本次会话的新文本 · 上限 " + limit
		if s.clipboardWarning() {
			note = "本次复制超过 " + limit + "，未同步；粘贴可能仍是旧内容。"
		}
	}
	sw.Description(note)
	sessOptionsNote(c, note)

	echo := s.KeyEcho
	sessOptionsSwitch(c, "按键回显", &echo, s.ViewOnly || s.Ended, func() {
		s.KeyEcho = echo
		if !echo {
			s.echoText = ""
		}
		if s.OnKeyEcho != nil {
			s.OnKeyEcho(echo)
		}
	})
	sessOptionsNote(c, "在被控画面底部显示本机按下的组合键，仅本机可见")
	ui.Row(c).FillWidth().Height(30).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "安全按键").FontSize(11).TextColor(colTxt2).Shrink(0)
		ui.Spacer(c)
		cad := ui.ButtonBase(c.Key("options-ctrl-alt-del")).Height(28).PaddingX(12).Radius(4).
			Background(colWhite).Border(1, colLine).Center().Label("发送 Ctrl+Alt+Del").
			Disabled(s.OnSendCtrlAltDel == nil || s.ViewOnly || s.Ended)
		if s.OnSendCtrlAltDel != nil && !s.ViewOnly && !s.Ended {
			cad = cad.OnClick(s.OnSendCtrlAltDel)
		}
		cad.Children(func() { ui.Text(c, "发送 Ctrl+Alt+Del").FontSize(12).TextColor(colTxt).PassThrough() })
	})
	if s.OnSendCtrlAltDel == nil {
		sessOptionsNote(c, "被控端尚未支持远程发送 Ctrl+Alt+Del")
	}
}

func (s *Session) optionsPrivacySection(c *ui.Context) {
	sessOptionsHeader(c, "隐私", "需被控端确认")
	privacy := s.PrivacyOn
	sessOptionsSwitch(c, "隐私黑屏", &privacy, s.OnSetPrivacy == nil || s.ViewOnly || s.Ended, func() {
		s.PrivacyOn = privacy
		s.OnSetPrivacy(privacy)
	})
	if s.OnSetPrivacy == nil {
		sessOptionsNote(c, "当前客户端未接入隐私模式控制通道")
	} else {
		sessOptionsNote(c, "开启后被控端屏幕熄灭，画面仍继续传输")
	}
	mode := "远端控制"
	if s.ViewOnly {
		mode = "仅观看"
	}
	sessInfoRow(c, "会话类型", mode)
}

func (s *Session) optionsSessionSection(c *ui.Context) {
	sessOptionsHeader(c, "会话", "")
	ui.Row(c).FillWidth().Height(30).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "重新连接").FontSize(11).TextColor(colTxt2).Shrink(0)
		ui.Spacer(c)
		reconn := ui.ButtonBase(c.Key("options-reconnect")).Height(28).PaddingX(12).Radius(4).
			Background(colWhite).Border(1, colLine).Center().Label("重新连接").Disabled(s.OnReconnect == nil)
		if s.OnReconnect != nil {
			reconn = reconn.OnClick(s.OnReconnect)
		}
		reconn.Children(func() { ui.Text(c, "重新连接").FontSize(12).TextColor(colTxt).PassThrough() })
	})
	if s.OnReconnect == nil {
		sessOptionsNote(c, "断开后请从首页重新发起连接")
	}
	if s.OnDisconnect != nil {
		btn := ui.ButtonBase(c.Key("options-disconnect")).FillWidth().Height(32).Radius(4).
			Background(colWhite).Border(1, ui.RGB(0xC8, 0x2F, 0x26)).Center().Label("断开连接").OnClick(func() {
			s.qualityOpen = false
			s.OnDisconnect()
		})
		btn.Children(func() { ui.Text(c, "断开连接").FontSize(12).TextColor(ui.RGB(0xC8, 0x2F, 0x26)).PassThrough() })
	}
}

func (s *Session) optionsFooter(c *ui.Context, d *optionsDialog) {
	if s.qualityDraftEdited {
		d.restoreAuto, d.autoFailed = false, false
	}
	_, valid := sessionQualityKbps(s.qualityMbps)
	canApply := valid && s.canEditQuality() && s.qualityDraftEdited
	action := s.applyOptionsPanel
	if d.restoreAuto {
		canApply = !s.QualityAutomatic && s.canRestoreAuto()
		action = func() {
			if s.qualityOpen && !s.qualityDraftEdited && !s.QualityAutomatic && s.canRestoreAuto() {
				d.autoFailed = !s.OnAutomaticQuality("Balanced")
				if !d.autoFailed {
					s.closeOptionsPanel()
				}
			}
		}
	}
	ui.Row(c).FillWidth().Height(32).Shrink(0).Gap(8).AlignItems(ui.Center).Justify(ui.End).Children(func() {
		// At high zoom the overview tab still collapses advanced settings.
		if w, _ := c.Size(); w >= 450 {
			settingsAction(c.Key("options-disclosure"), "收起高级设置", func() { d.tab = optionsSummary })
			ui.Spacer(c)
		}
		switch {
		case s.QualityBusy:
			ui.Text(c, "画质调整中…").FontSize(11).TextColor(colTxt2)
		case d.autoFailed && !s.QualityAutomatic:
			ui.Text(c, "恢复失败，请重试").FontSize(11).TextColor(colQualityError)
		case s.qualityDraftEdited && !valid:
			ui.Text(c, "请检查码率").FontSize(11).TextColor(colQualityError)
		case canApply && d.restoreAuto:
			ui.Text(c, "待应用：自动画质").FontSize(11).TextColor(colBlueD)
		case canApply:
			ui.Text(c, "待应用：手动画质").FontSize(11).TextColor(colBlueD)
		}
		cancel := ui.ButtonBase(c.Key("options-cancel")).Width(84).MaxWidthPercent(23).Height(32).Radius(4).
			Background(colWhite).Border(1, colLine).Center().Label("取消").OnClick(s.closeOptionsPanel)
		cancel.Children(func() { ui.Text(c, "取消").FontSize(13).TextColor(colTxt).PassThrough() })
		apply := ui.ButtonBase(c.Key("options-apply")).Width(96).MaxWidthPercent(23).Height(32).Radius(4).
			Background(colBlueD).Center().Label("应用").Disabled(!canApply).DimDisabled(false)
		fg := colWhite
		if canApply {
			apply = apply.OnClick(action)
		} else {
			apply = apply.Background(colField)
			fg = colTxt2
		}
		apply.Children(func() { ui.Text(c, "应用").FontSize(13).TextColor(fg).PassThrough() })
	})
}
