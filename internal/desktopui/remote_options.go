package desktopui

import (
	"fmt"

	"github.com/egoist/mygo/style"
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
	tab                                   *ui.Signal[int]
	scroll                                [len(optionsTabs)]*ui.ScrollState
	restoreAuto, autoFailed, policyFailed bool
}

// Keep the tab strip and the footer outside the scroller. Use equal targets
// rather than shrinking the last tab when the window gets narrow.
func optionsTabStrip(selected *ui.Signal[int]) {
	tabs := ui.TabsBase(selected)
	tabs.List.Key("options-tabs").Style(style.Grow(1), style.Basis(0), style.MinWidth(0), style.Gap(3)).Children(func() {
		for _, label := range optionsTabs {
			tabs.Tab().Label(label).Style(style.Grow(1), style.Basis(0), style.MinWidth(0), style.Height(30),
				style.Align(style.Center), style.Justify(style.Center), style.Radius(5), style.TextColor(colTxt2),
				style.Hover(style.Background(colField)), style.Checked(style.Background(colBluePale), style.TextColor(colBlueD))).
				Children(func() { ui.Text(label).Style(style.FontSize(13), style.NoWrap(true)) })
		}
	})
}

// The dialog owns its tab selection and each page's scroll position. Only a
// new opening starts on the summary. The picture editor stays mounted while
// the readings, notices and host capabilities change.
func (s *Session) optionsPanel() {
	c := ui.Current()
	ui.DialogBase(boolSignal(&s.qualityOpen), func(back, panel ui.Element) {
		back.Style(style.Background(style.RGBA(0, 0, 0, .32)))
		d := &optionsDialog{tab: ui.NewSignal(optionsSummary)}
		for i := range d.scroll {
			d.scroll[i] = ui.NewScrollState()
		}
		panel.Key("options-dialog").Label("远控选项").Style(style.Width(520), style.MaxWidth(style.Percent(96)),
			style.Height(func() float32 {
				if d.tab.Get() == optionsSummary {
					return 284
				}
				return 510
			}), style.MaxHeight(style.Percent(96)), style.Radius(8), style.Background(colWhite),
			style.BorderWidth(1), style.BorderColor(colLine), style.Overflow(style.Clip))
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(6, 12), style.Gap(4)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.NoShrink(true), style.Gap(12), style.Align(style.Center)).Children(func() {
				ui.Show(func() bool { return c.Size().Get().Width >= 330 }, func() {
					ui.Text("远控选项").Style(style.FontSize(16), style.FontWeight(style.Bold), style.TextColor(colTxt), style.NoShrink(true))
				})
				optionsTabStrip(d.tab)
			})
			ui.DynamicOn(d.tab.Get, func(tab int) {
				if tab == optionsSummary {
					s.basicOptionsSummary(d)
					ui.Row().Style(style.Width(style.Fill), style.NoShrink(true), style.Justify(style.End)).Children(func() {
						settingsAction("高级设置", func() { d.tab.Set(optionsPicture) })
						ui.Spacer()
						settingsAction("关闭选项", s.closeOptionsPanel)
					})
					return
				}
				ui.ScrollView().Key(optionsTabs[tab]).TrackScroll(d.scroll[tab]).KeepScrollbars(true).
					Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0), style.Padding(0, 12, 0, 0), style.Gap(4)).Children(func() {
					if tab == optionsPicture {
						s.optionsQualitySection(d)
						return
					}
					ui.Dynamic(func() {
						revision()
						switch tab {
						case optionsMouse:
							s.optionsInputSection()
						case optionsDisplay:
							s.optionsDisplaySection()
						case optionsPrivacy:
							s.optionsPrivacySection()
						case optionsSession:
							s.optionsSessionSection()
							settingsAction("连接信息与诊断", func() {
								s.closeOptionsPanel()
								s.openConnectionInfo()
							})
						}
					})
				})
				ui.Box().Style(style.Width(style.Fill), style.Height(1), style.NoShrink(true), style.Background(colLine))
				ui.Dynamic(func() { revision(); s.optionsFooter(d) })
			})
		})
	})
}

func (s *Session) basicOptionsSummary(d *optionsDialog) {
	c := ui.Current()
	pin := ui.NewMemo(func() bool {
		size := c.Size().Get()
		return size.Width >= 330 && size.Height >= 220
	})
	reading := func() {
		revision()
		mode, current, _ := s.qualitySummary()
		optionsReading(mode, current)
	}
	ui.Show(pin, func() { ui.Dynamic(reading) })
	ui.ScrollView().Key("simple-options").TrackScroll(d.scroll[optionsSummary]).
		Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0), style.Padding(0, 12), style.Gap(6)).
		KeepScrollbars(true).Children(func() {
		ui.Dynamic(func() {
			revision()
			mode, current, note := s.qualitySummary()
			if !pin.Get() {
				optionsReading(mode, current)
			}
			automatic := s.QualityAutomatic && !s.Ended && !s.ViewOnly
			canChoose := automatic && s.QualityControl && s.hasExtendedQuality() && s.OnAutomaticQuality != nil
			if automatic && s.QualityAutoReason != "" && !canChoose {
				ui.Text("根据设备和网络自动选择画质，通常无需手动调整。").Style(style.FontSize(13), style.TextColor(colTxt))
			}
			ui.Text(note).Style(style.FontSize(13), style.TextColor(colTxt2), style.Width(style.Fill))
			if canChoose {
				s.optionsPolicy(d)
			}
			if !s.ViewOnly && !s.Ended && s.OnCaptureMouse != nil {
				ui.Text("鼠标："+mousePolicies[s.mouse.policy]+"  ·  输入法：远端").Style(style.FontSize(12), style.TextColor(colTxt2))
			}
			if !s.Ended && s.QualityBusy {
				ui.Text("正在等待对方确认。").Style(style.FontSize(12), style.TextColor(colTxt2))
			}
			if !s.Ended && s.QualityNotice != "" {
				ui.Text(s.QualityNotice).Style(style.FontSize(12), style.TextColor(colTxt), style.Width(style.Fill))
			}
		})
	})
}

// Like the title-bar shortcut, this changes only the next automatic
// decision. Never convert a pending manual edit into a policy change.
func (s *Session) optionsPolicy(d *optionsDialog) {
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
	sessOptionsHeader("自动调节偏好", note)
	optionsModes("自动调节偏好", labels[:], current, !s.canRestoreAuto() || s.qualityDraftEdited, func(i int) {
		if i != current && s.QualityAutomatic && !s.qualityDraftEdited && s.canRestoreAuto() {
			d.policyFailed = !s.OnAutomaticQuality(sessionAdaptationPolicies[i].policy)
		}
	})
	if d.policyFailed {
		ui.Text("偏好未更新，请重试").Style(style.FontSize(12), style.TextColor(colQualityError))
	}
}

func optionsReading(mode, current string) {
	ui.Column().Style(style.Width(style.Fill), style.NoShrink(true), style.Padding(8, 12), style.Gap(5), style.Radius(6), style.Background(colField)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Wrap(true), style.Align(style.Center)).Children(func() {
			ui.Text("当前画质").Style(style.FontSize(13), style.TextColor(colTxt2))
			ui.Spacer()
			ui.Text("画质模式："+mode).Style(style.FontSize(13), style.FontWeight(style.Bold), style.TextColor(colTxt), style.Padding(2, 8), style.Radius(4), style.Background(colBluePale))
		})
		ui.Text(current).Style(style.FontSize(16), style.FontWeight(style.Bold), style.TextColor(colTxt), style.Width(style.Fill))
	})
}

func sessOptionsHeader(title, note string) {
	ui.Box().Style(style.Width(style.Fill), style.Height(2), style.NoShrink(true))
	ui.Row().Style(style.Width(style.Fill), style.Align(style.Center)).Children(func() {
		ui.Text(title).Style(style.FontSize(12), style.FontWeight(style.Bold), style.TextColor(colTxt), style.NoShrink(true))
		ui.Spacer()
		if note != "" {
			ui.Text(note).Style(style.FontSize(11), style.TextColor(colTxt2), style.NoWrap(true))
		}
	})
}

func sessOptionsNote(text string) {
	ui.Text(text).Style(style.FontSize(11), style.TextColor(colTxt2), style.Width(style.Fill))
}

func sessOptionsSwitch(label string, on *bool, disabled bool, applied func()) ui.Element {
	var sw ui.Element
	ui.Row().Style(style.Width(style.Fill), style.Height(30), style.Align(style.Center)).Children(func() {
		caption := ui.Text(label).Style(style.FontSize(11), style.TextColor(colTxt2), style.NoShrink(true))
		ui.Spacer()
		state := ui.NewSignal(*on)
		sw = ui.Switch(state, "").LabelledBy(caption).Disabled(disabled)
		if !disabled {
			sw.OnChange(action(func() { *on = state.Peek(); applied() }))
		}
	})
	return sw
}

func (s *Session) canRestoreAuto() bool {
	return s.canEditQuality() && s.hasExtendedQuality() && s.OnAutomaticQuality != nil
}

func (d *optionsDialog) manual(s *Session) bool {
	return s.qualityDraftEdited || !s.QualityAutomatic && !d.restoreAuto && s.QualityDesiredKbps > 0
}

func (s *Session) optionsQualitySection(d *optionsDialog) {
	c := ui.Current()
	ui.Column().Key("picture").Style(style.Width(style.Fill), style.Padding(0, 0, 8, 0), style.Gap(5), style.Align(style.Stretch)).Children(func() {
		ui.Dynamic(func() {
			revision()
			enabled, extended := s.canEditQuality(), s.hasExtendedQuality()
			automatic := !s.qualityDraftEdited && (s.QualityAutomatic || d.restoreAuto)
			manual, sel := d.manual(s), s.qualityDraftMode()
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
			ui.Row().Style(style.Width(style.Fill), style.Wrap(true), style.Gap(5), style.Align(style.Center)).Children(func() {
				ui.Text("画质模式").Style(style.FontSize(12), style.FontWeight(style.Bold), style.TextColor(colTxt), style.NoWrap(true))
				qualityChip("自动", automatic, s.canRestoreAuto(), func() {
					d.restoreAuto, s.qualityDraftEdited = true, false
				})
				qualityChip("手动", manual, enabled, func() { s.qualityDraftEdited = true })
				ui.Text(hint).Style(style.FontSize(11), style.TextColor(colTxt2))
			})
			if !s.Ended && !s.ViewOnly && !extended {
				if !s.QualityControl || s.OnQuality == nil {
					sessOptionsNote("当前会话未协商远端画质调节。")
				} else {
					sessOptionsNote("旧版被控端仅支持码率；应用时不发送帧率或色彩。")
				}
			}
			if s.QualitySettings {
				// Let the longest two-line tier (4K144) keep its full caption at high zoom.
				ui.Row().Style(style.Width(style.Fill), style.Wrap(true), style.Gap(5)).Children(func() {
					for i, mode := range sessionQualityModes {
						ui.Column().Key(mode.label).Style(style.MinWidth(97), style.Grow(1)).Children(func() {
							qualityTierChip(mode.label, mode.chipDetail(), manual && sel == i, enabled && extended && s.modeSupported(mode), func() {
								s.qualityMbps, s.qualityDraftFPS, s.qualityDraftColor = sessionMbpsText(mode.kbps), mode.fps, mode.color
								s.qualityDraftEdited = true
							})
						})
					}
				})
			}
		})
		ui.Row().Style(style.Width(style.Fill), style.Wrap(true), style.Gap(5), style.Align(style.Center)).Children(func() {
			ui.Text("码率").Style(style.FontSize(11), style.TextColor(colTxt2), style.NoWrap(true))
			ui.Dynamic(func() {
				revision()
				enabled, manual := s.canEditQuality(), d.manual(s)
				draftKbps, valid := sessionQualityKbps(s.qualityMbps)
				for _, p := range sessionQualityPresets {
					qualityChip(p.label+" "+p.detail, manual && valid && draftKbps == p.kbps, enabled, func() { s.qualityMbps, s.qualityDraftEdited = sessionMbpsText(p.kbps), true })
				}
			})
			ui.Row().Style(style.NoShrink(true), style.Gap(5), style.Align(style.Center)).Children(func() {
				ui.Text("自定义").Style(style.FontSize(11), style.TextColor(colTxt2), style.NoWrap(true))
				s.optionsMbpsField(d)
				ui.Text("Mbps").Style(style.FontSize(11), style.TextColor(colTxt2), style.NoWrap(true))
			})
		})
		ui.Dynamic(func() {
			revision()
			enabled, extended, manual := s.canEditQuality(), s.hasExtendedQuality(), d.manual(s)
			_, valid := sessionQualityKbps(s.qualityMbps)
			if enabled && manual && !valid {
				ui.Text(qualityInputError).Style(style.FontSize(11), style.TextColor(colQualityError))
			} else {
				sessOptionsNote(qualityInputHint)
			}
			ui.Text("帧率").Style(style.FontSize(11), style.TextColor(colTxt2))
			columns := 4
			if c.Size().Get().Width < 360 {
				columns = 2 // "跟随被控端" needs room for all five characters.
			}
			ui.Box().Style(style.Columns(style.Repeat(columns, style.Fr(1))), style.Gap(5)).Children(func() {
				for _, rate := range sessionFrameRates {
					qualityChip(rate.label, manual && s.qualityDraftFPS == rate.fps, enabled && extended && s.fpsSupported(rate.fps), func() { s.qualityDraftFPS, s.qualityDraftEdited = rate.fps, true })
				}
			})
			if s.QualitySettings {
				ui.Text("色彩").Style(style.FontSize(11), style.TextColor(colTxt2))
				ui.Row().Style(style.Width(style.Fill), style.Wrap(true), style.Gap(5)).Children(func() {
					for _, mode := range sessionColors {
						qualityChip(mode.label+" · "+mode.detail, manual && s.qualityDraftColor == mode.color, enabled && extended, func() { s.qualityDraftColor, s.qualityDraftEdited = mode.color, true })
					}
				})
				if manual && s.qualityDraftColor != 0 {
					sessOptionsNote("当前采集与编码为 8 位 NV12；被控端未启用真彩/HDR 时会自动回落到常规色彩。")
				}
				if note := s.qualityCeilingNote(); note != "" {
					sessOptionsNote(note)
				}
			}
		})
		// Changing telemetry and notices must not push an active editor away.
		ui.Dynamic(func() {
			revision()
			requested, target, received, relay := s.qualityReadings()
			ui.Column().Key("telemetry").Style(style.Width(style.Fill), style.Padding(6, 9), style.Gap(3), style.Radius(6), style.Background(colField), style.Align(style.Stretch)).Children(func() {
				if s.Preview {
					ui.Text("演示读数（合成）").Style(style.FontSize(10), style.FontWeight(style.Bold), style.TextColor(colTxt2))
				}
				ui.Row().Style(style.Width(style.Fill), style.Wrap(true), style.Gap(6)).Children(func() {
					reading := func(text string, color style.Color) {
						ui.Text(text).Style(style.Basis(220), style.MinWidth(0), style.Grow(1), style.FontSize(12), style.TextColor(color))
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
				sessOptionsNote("正在调整画质，请稍候…")
			}
			if s.QualityNotice != "" {
				sessOptionsNote(s.QualityNotice)
			}
		})
	})
}

func (s *Session) optionsMbpsField(d *optionsDialog) {
	c := ui.Current()
	// User edits begin a manual draft. Programmatic changes from a preset
	// or the controller do not trigger OnChange or move the caret.
	text := editSignal(&s.qualityMbps)
	invalid := ui.NewMemo(func() bool {
		revision()
		_, valid := sessionQualityKbps(text.Get())
		return s.canEditQuality() && d.manual(s) && !valid
	})
	field := ui.TextInputBase(text).Placeholder("例如 12.5").OnChange(action(func() {
		s.qualityMbps = text.Peek()
		s.qualityDraftEdited = true
	})).Key("mbps").Style(style.Width(100), style.Height(30), style.Padding(0, 8), style.Radius(6),
		style.Background(colWhite), style.BorderWidth(1), style.BorderColor(func() style.Color {
			if invalid.Get() {
				return colQualityError
			}
			return colLine
		}), style.FontSize(12), style.TextColor(colTxt)).
		Label(qualityInputLabel).Description(qualityInputHint).Invalid(invalid)
	// A background recommendation can be awaiting an ACK mid-keystroke.
	// Keep the draft editable, but leave Apply gated by canEditQuality.
	disabled := ui.NewMemo(func() bool {
		revision()
		return !s.canDraftQuality() || s.QualityBusy && !s.qualityDraftEdited && !field.Focused()
	})
	field.Disabled(disabled).ReadOnly(disabled)
	inView := field.InView(ui.InViewOptions{})
	ui.Watch(c.Size().Get, func(_, prev ui.Size) {
		if prev != (ui.Size{}) && field.Focused() && inView.Peek() {
			field.ScrollIntoView(ui.ScrollIntoViewOptions{})
		}
	})
}

func (s *Session) optionsDisplaySection() {
	sessOptionsHeader("画面缩放", "立即生效 · 仅本机")
	optionsModes("画面缩放", sessionScaleLabels, int(s.videoScale), false, func(i int) {
		s.setVideoScale(sessionScale(i))
	})
	full := s.IsFullscreen != nil && s.IsFullscreen()
	sessOptionsSwitch("全屏", &full, s.OnFullscreen == nil, func() {
		if s.OnFullscreen != nil {
			s.OnFullscreen()
		}
	})
	bar := !s.controlBarHidden
	sessOptionsSwitch("窗口模式显示标题栏", &bar, false, func() {
		s.ToggleControlBar()
	})
	stats := s.ShowStats
	sessOptionsSwitch("显示网络状态", &stats, false, func() {
		s.setStatsVisible(stats)
	})
}

func optionsModes(title string, labels []string, sel int, disabled bool, choose func(int)) ui.Element {
	state := ui.NewSignal(sel)
	modes := ui.SegmentedBase(state)
	theme := ui.Current().Theme()
	inset, active := theme.Space(.5), style.Palette.Background
	if theme.Dark {
		active = style.Palette.SurfacePressed
	}
	var selected ui.Element
	track := modes.Group.Label(title).Disabled(disabled).Style(style.Width(style.Fill), style.Wrap(true),
		style.Align(style.Stretch), style.Padding(inset), style.Gap(inset), style.Radius(theme.Radius),
		style.Background(style.Palette.Surface), style.BorderWidth(1), style.BorderColor(style.Palette.Border))
	if !disabled {
		track.OnChange(action(func() { choose(state.Peek()) }))
	}
	track.Children(func() {
		for i, label := range labels {
			mode := modes.Segment().Label(label).Style(style.Grow(1), style.Basis(0), style.MinWidth(56),
				style.Padding(5, 2), style.Align(style.Center), style.Justify(style.Center),
				style.Radius(max(0, theme.Radius-inset)), style.TextColor(style.Palette.Text),
				style.Hover(style.Background(style.Palette.SurfaceHover)), style.Pressed(style.Background(style.Palette.SurfacePressed)),
				style.Checked(style.Background(active), style.Shadow(style.BoxShadow{Y: 1, Blur: 2, Color: style.RGBA(0, 0, 0, .12)})))
			if i == sel {
				selected = mode
				// Reselecting a mouse mode after a capture failure retries it.
				if !disabled {
					mode.OnClick(action(func() { choose(i) }))
				}
			}
			mode.Children(func() { ui.Text(label).Style(style.FontSize(13), style.SingleLine(true)) })
		}
	})
	return selected
}

func (s *Session) optionsMouseModes() {
	sessOptionsHeader("鼠标模式", "输入法由远端处理")
	disabled := s.OnCaptureMouse == nil || s.ViewOnly || s.Ended
	selected := optionsModes("鼠标模式", mousePolicies, int(s.mouse.policy), disabled, func(i int) {
		s.setMousePolicy(mousePolicy(i))
	})
	switch {
	case disabled:
		sessOptionsNote("当前会话不可控制鼠标")
	case s.mouse.policy == mouseDesktop:
		sessOptionsNote("始终使用桌面指针，适合办公和需要点击定位的游戏。")
	case s.mouse.fallback:
		hint := "鼠标捕获失败，已恢复桌面指针。重选「" + mousePolicies[s.mouse.policy] + "」并关闭选项，再单击画面重试。"
		selected.Description(hint)
		sessOptionsNote(hint)
	case s.mouse.policy == mouseGame:
		sessOptionsNote("单击画面捕获相对移动，按 Shift + Esc 释放鼠标。")
	case !s.mouse.supported:
		sessOptionsNote("对端未提供视角状态，默认使用桌面指针。可手动选游戏。")
	default:
		sessOptionsNote("跟随远端锁定与释放指针。游戏中按 Shift + Esc 可临时释放。")
	}
}

func (s *Session) optionsInputSection() {
	s.optionsMouseModes()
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
	sw := sessOptionsSwitch("剪贴板同步", &clip, setSync == nil, func() {
		if s.OnClipboardSync != nil && !s.ViewOnly && !s.Ended {
			s.ClipboardSyncOn, s.ClipboardOverLimit = clip, false
			s.OnClipboardSync(clip)
		}
	})
	if limit != "" {
		note = "仅同步本次会话的新文本 · 上限 " + limit
		if s.clipboardWarning() {
			note = "本次复制超过 " + limit + "，未同步；粘贴可能仍是旧内容。"
		}
	}
	sw.Description(note)
	sessOptionsNote(note)

	echo := s.KeyEcho
	sessOptionsSwitch("按键回显", &echo, s.ViewOnly || s.Ended, func() {
		s.KeyEcho = echo
		if !echo {
			s.echoText = ""
		}
		if s.OnKeyEcho != nil {
			s.OnKeyEcho(echo)
		}
	})
	sessOptionsNote("在被控画面底部显示本机按下的组合键，仅本机可见")
	ui.Row().Style(style.Width(style.Fill), style.Height(30), style.Align(style.Center)).Children(func() {
		ui.Text("安全按键").Style(style.FontSize(11), style.TextColor(colTxt2), style.NoShrink(true))
		ui.Spacer()
		cad := ui.ButtonBase().Key("options-ctrl-alt-del").Style(style.Height(28), style.Padding(0, 12, 0, 12), style.Radius(4), style.Background(colWhite), style.BorderWidth(1), style.BorderColor(colLine), style.Align(style.Center), style.Justify(style.Center)).Label("发送 Ctrl+Alt+Del").
			Disabled(s.OnSendCtrlAltDel == nil || s.ViewOnly || s.Ended)
		if s.OnSendCtrlAltDel != nil && !s.ViewOnly && !s.Ended {
			cad.OnClick(action(func() {
				if s.OnSendCtrlAltDel != nil && !s.ViewOnly && !s.Ended {
					s.OnSendCtrlAltDel()
				}
			}))
		}
		cad.Children(func() {
			ui.Text("发送 Ctrl+Alt+Del").Style(style.FontSize(12), style.TextColor(colTxt)).PassThrough(true)
		})
	})
	if s.OnSendCtrlAltDel == nil {
		sessOptionsNote("被控端尚未支持远程发送 Ctrl+Alt+Del")
	}
}

func (s *Session) optionsPrivacySection() {
	sessOptionsHeader("隐私", "需被控端确认")
	privacy := s.PrivacyOn
	sessOptionsSwitch("隐私黑屏", &privacy, s.OnSetPrivacy == nil || s.ViewOnly || s.Ended, func() {
		if s.OnSetPrivacy != nil && !s.ViewOnly && !s.Ended {
			s.PrivacyOn = privacy
			s.OnSetPrivacy(privacy)
		}
	})
	if s.OnSetPrivacy == nil {
		sessOptionsNote("当前客户端未接入隐私模式控制通道")
	} else {
		sessOptionsNote("开启后被控端屏幕熄灭，画面仍继续传输")
	}
	mode := "远端控制"
	if s.ViewOnly {
		mode = "仅观看"
	}
	sessInfoRow("会话类型", mode)
}

func (s *Session) optionsSessionSection() {
	sessOptionsHeader("会话", "")
	ui.Row().Style(style.Width(style.Fill), style.Height(30), style.Align(style.Center)).Children(func() {
		ui.Text("重新连接").Style(style.FontSize(11), style.TextColor(colTxt2), style.NoShrink(true))
		ui.Spacer()
		reconn := ui.ButtonBase().Key("options-reconnect").Style(style.Height(28), style.Padding(0, 12, 0, 12), style.Radius(4), style.Background(colWhite), style.BorderWidth(1), style.BorderColor(colLine), style.Align(style.Center), style.Justify(style.Center)).Label("重新连接").Disabled(s.OnReconnect == nil)
		if s.OnReconnect != nil {
			reconn.OnClick(action(s.OnReconnect))
		}
		reconn.Children(func() { ui.Text("重新连接").Style(style.FontSize(12), style.TextColor(colTxt)).PassThrough(true) })
	})
	if s.OnReconnect == nil {
		sessOptionsNote("断开后请从首页重新发起连接")
	}
	if s.OnDisconnect != nil {
		btn := ui.ButtonBase().Key("options-disconnect").Style(style.Width(style.Fill), style.Height(32), style.Radius(4), style.Background(colWhite), style.BorderWidth(1), style.BorderColor(style.RGB(0xC8, 0x2F, 0x26)), style.Align(style.Center), style.Justify(style.Center)).Label("断开连接").OnClick(action(func() {
			s.qualityOpen = false
			if s.OnDisconnect != nil {
				s.OnDisconnect()
			}
		}))
		btn.Children(func() {
			ui.Text("断开连接").Style(style.FontSize(12), style.TextColor(style.RGB(0xC8, 0x2F, 0x26))).PassThrough(true)
		})
	}
}

func (s *Session) optionsFooter(d *optionsDialog) {
	c := ui.Current()
	if s.qualityDraftEdited {
		d.restoreAuto, d.autoFailed = false, false
	}
	_, valid := sessionQualityKbps(s.qualityMbps)
	canApply := valid && s.canEditQuality() && s.qualityDraftEdited
	applyDraft := s.applyOptionsPanel
	if d.restoreAuto {
		canApply = !s.QualityAutomatic && s.canRestoreAuto()
		applyDraft = func() {
			if s.qualityOpen && !s.qualityDraftEdited && !s.QualityAutomatic && s.canRestoreAuto() {
				d.autoFailed = !s.OnAutomaticQuality("Balanced")
				if !d.autoFailed {
					s.closeOptionsPanel()
				}
			}
		}
	}
	ui.Row().Style(style.Width(style.Fill), style.Height(32), style.NoShrink(true), style.Gap(8), style.Align(style.Center), style.Justify(style.End)).Children(func() {
		// At high zoom the overview tab still collapses advanced settings.
		if c.Size().Get().Width >= 450 {
			settingsAction("收起高级设置", func() { d.tab.Set(optionsSummary) })
			ui.Spacer()
		}
		switch {
		case s.QualityBusy:
			ui.Text("画质调整中…").Style(style.FontSize(11), style.TextColor(colTxt2))
		case d.autoFailed && !s.QualityAutomatic:
			ui.Text("恢复失败，请重试").Style(style.FontSize(11), style.TextColor(colQualityError))
		case s.qualityDraftEdited && !valid:
			ui.Text("请检查码率").Style(style.FontSize(11), style.TextColor(colQualityError))
		case canApply && d.restoreAuto:
			ui.Text("待应用：自动画质").Style(style.FontSize(11), style.TextColor(colBlueD))
		case canApply:
			ui.Text("待应用：手动画质").Style(style.FontSize(11), style.TextColor(colBlueD))
		}
		cancel := ui.ButtonBase().Key("options-cancel").Style(style.Width(84), style.MaxWidth(style.Percent(23)), style.Height(32), style.Radius(4), style.Background(colWhite), style.BorderWidth(1), style.BorderColor(colLine), style.Align(style.Center), style.Justify(style.Center)).Label("取消").OnClick(action(s.closeOptionsPanel))
		cancel.Children(func() { ui.Text("取消").Style(style.FontSize(13), style.TextColor(colTxt)).PassThrough(true) })
		apply := ui.ButtonBase().Key("options-apply").Style(style.Width(96), style.MaxWidth(style.Percent(23)), style.Height(32), style.Radius(4), style.Background(colBlueD), style.Align(style.Center), style.Justify(style.Center)).Label("应用").Disabled(!canApply).DimDisabled(false)
		fg := colWhite
		if canApply {
			apply.OnClick(action(applyDraft))
		} else {
			apply.Style(style.Background(colField))
			fg = colTxt2
		}
		apply.Children(func() { ui.Text("应用").Style(style.FontSize(13), style.TextColor(fg)).PassThrough(true) })
	})
}
