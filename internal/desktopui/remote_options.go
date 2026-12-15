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
	{label: "流畅", kbps: 2000, fps: 30, color: 0},
	{label: "均衡", kbps: 8000, fps: 60, color: 0},
	{label: "高清", kbps: 14000, fps: 60, color: 0},
	{label: "超清", kbps: 30000, fps: 60, color: 0},
	{label: "4K60", kbps: 40000, fps: 60, minWidth: fourKWidth, minHeight: fourKHeight},
	{label: "4K120", kbps: 60000, fps: 120, minWidth: fourKWidth, minHeight: fourKHeight},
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
	s.qualityOpen = true
	s.menuOpen, s.open, s.displayMenu = false, false, false
}

func (s *Session) closeOptionsPanel() { s.qualityOpen = false }

func (s *Session) applyOptionsPanel() {
	if !s.qualityOpen {
		return
	}
	kbps, valid := sessionQualityKbps(s.qualityMbps)
	if valid && s.requestPicture(kbps, s.qualityDraftFPS, s.qualityDraftColor) {
		s.closeOptionsPanel()
	}
}

// optionsPanel is the in-session 远控选项 dialog. It overlays the canvas so
// the remote preview stays live behind it.
func (s *Session) optionsPanel(c *ui.Context) {
	if !s.qualityOpen {
		return
	}
	ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).
		AlignItems(ui.Center).Justify(ui.Center).Background(ui.RGBA(0x00, 0x00, 0x00, 0.42)).Children(func() {
		panel := ui.Column(c.Key("options-dialog")).Width(468).MaxWidthPercent(96).MaxHeightPercent(96).Padding(14).Gap(8).Radius(8).
			Background(colWhite).Border(1, colLine)
		// Disclosure belongs to this dialog instance; reopening starts simple without writing a preference.
		advanced := ui.Local(panel, "advanced", func() bool { return false })
		if *advanced {
			panel.Height(566)
		} else {
			panel.Height(284)
		}
		panel.Children(func() {
			ui.Row(c).FillWidth().Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "远控选项").FontSize(16).Bold().TextColor(colTxt)
				ui.Spacer(c)
				label := "高级设置"
				if *advanced {
					label = "收起高级设置"
				}
				settingsAction(c.Key("options-disclosure"), label, func() { *advanced = !*advanced })
			})
			if !*advanced {
				ui.Scroll(c.Key("simple-options")).FillWidth().Grow(1).MinHeight(0).Children(func() { s.basicOptionsSummary(c) })
				ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
					settingsAction(c.Key("close-options"), "关闭选项", s.closeOptionsPanel)
				})
				return
			}
			ui.Text(c, "画质在应用后由被控端确认；窗口缩放等本机选项立即生效。").FontSize(11).TextColor(colTxt2).FillWidth()
			ui.Scroll(c.Key("advanced-options")).FillWidth().Grow(1).MinHeight(0).Children(func() {
				s.optionsQualitySection(c)
				s.optionsDisplaySection(c)
				s.optionsInputSection(c)
				s.optionsPrivacySection(c)
				s.optionsSessionSection(c)
				settingsAction(c.Key("connection-details"), "连接信息与诊断", func() {
					s.closeOptionsPanel()
					s.openConnectionInfo()
				})
			})
			ui.Box(c).FillWidth().Height(1).Shrink(0).Background(colLine)
			s.optionsFooter(c)
		})
	})
}

func (s *Session) basicOptionsSummary(c *ui.Context) {
	mode, current, note := s.qualitySummary()
	ui.Column(c).FillWidth().MinWidth(0).Padding(12).Gap(6).Radius(6).Background(colField).AlignItems(ui.Stretch).Children(func() {
		ui.Text(c, "画质模式："+mode).FontSize(14).Bold().TextColor(colTxt)
		ui.Text(c, note).FontSize(12).TextColor(colTxt2)
		settingsDivider(c)
		ui.Text(c, "当前画质").FontSize(13).Bold().TextColor(colTxt)
		ui.Text(c, current).FontSize(13).TextColor(colTxt)
		if !s.ViewOnly && !s.Ended && s.OnCaptureMouse != nil {
			ui.Text(c, "鼠标："+mousePolicies[s.mouse.policy]+"  ·  输入法：远端").FontSize(12).TextColor(colTxt2)
		}
		if !s.Ended && s.QualityBusy {
			ui.Text(c, "正在等待对方确认。").FontSize(12).TextColor(colTxt2)
		}
		if !s.Ended && s.QualityNotice != "" {
			ui.Text(c, s.QualityNotice).FontSize(12).TextColor(colTxt2)
		}
	})
}

func sessOptionsHeader(c *ui.Context, title, note string) {
	ui.Box(c).FillWidth().Height(2).Shrink(0)
	ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
		ui.Text(c, title).FontSize(12).Bold().TextColor(colTxt).Shrink(0)
		ui.Spacer(c)
		if note != "" {
			ui.Text(c, note).FontSize(10).TextColor(colTxt3).NoWrap()
		}
	})
}

func sessOptionsNote(c *ui.Context, text string) {
	ui.Text(c, text).FontSize(10).TextColor(colTxt3).FillWidth()
}

func sessOptionsSwitch(c *ui.Context, label string, on *bool, disabled bool, applied func()) {
	ui.Row(c).FillWidth().Height(30).AlignItems(ui.Center).Children(func() {
		ui.Text(c, label).FontSize(11).TextColor(colTxt2).Shrink(0)
		ui.Spacer(c)
		sw := ui.Switch(c, on).Disabled(disabled)
		if !disabled && sw.Changed() {
			applied()
		}
	})
}

func (s *Session) optionsQualitySection(c *ui.Context) {
	enabled := s.canEditQuality()
	extended := s.hasExtendedQuality()
	ui.Column(c.Key("picture")).FillWidth().Padding(0, 0, 8, 0).Gap(5).AlignItems(ui.Stretch).Children(func() {
		sessOptionsHeader(c, "画质", "需被控端确认")
		requested, target, received, relay := s.qualityReadings()
		ui.Column(c.Key("telemetry")).FillWidth().Padding(6, 9).Gap(3).Radius(6).Background(colField).AlignItems(ui.Stretch).Children(func() {
			if s.Preview {
				ui.Text(c, "演示读数（合成）").FontSize(10).Bold().TextColor(colTxt2)
			}
			ui.Text(c, "期望设置："+requested).FontSize(11).TextColor(colTxt2)
			ui.Text(c, "编码目标："+target).FontSize(11).TextColor(colTxt)
			ui.Text(c, "实测接收："+received).FontSize(11).TextColor(colTxt2)
			if relay != "" {
				ui.Text(c, relayCapLabel+"："+relay).FontSize(11).TextColor(colBlueD)
			}
		})
		switch {
		case s.Ended:
			sessOptionsNote(c, "会话已结束，画质控件已停用。")
		case s.ViewOnly:
			sessOptionsNote(c, "观看模式不发送画质请求。")
		case !s.QualityControl || (!extended && s.OnQuality == nil):
			sessOptionsNote(c, "当前会话未协商远端画质调节。")
		case !extended:
			sessOptionsNote(c, "旧版被控端仅支持码率；应用时不发送帧率或色彩。")
		}
		if s.QualitySettings {
			ui.Text(c, "画质模式").FontSize(11).TextColor(colTxt2)
			sel := s.qualityDraftMode()
			ui.Grid(c).Columns(4).Gap(5).Children(func() {
				for i, mode := range sessionQualityModes {
					qualityTierChip(c, mode.label, mode.chipDetail(), sel == i, enabled && extended && s.modeSupported(mode), func() {
						s.qualityMbps, s.qualityDraftFPS, s.qualityDraftColor = sessionMbpsText(mode.kbps), mode.fps, mode.color
					})
				}
				if sel == len(sessionQualityModes) {
					ui.Text(c, "自定义组合").AlignSelf(ui.Center).FontSize(10).TextColor(colTxt2)
				}
			})
			if note := s.qualityCeilingNote(); note != "" {
				sessOptionsNote(c, note)
			}
		}
		ui.Text(c, "码率").FontSize(11).TextColor(colTxt2)
		draftKbps, valid := sessionQualityKbps(s.qualityMbps)
		ui.Row(c).FillWidth().Wrap().Gap(5).Children(func() {
			for _, p := range sessionQualityPresets {
				qualityChip(c, p.label+" "+p.detail, valid && draftKbps == p.kbps, enabled, func() { s.qualityMbps = sessionMbpsText(p.kbps) })
			}
		})
		ui.Row(c).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "自定义码率").FontSize(11).TextColor(colTxt2).NoWrap()
			qualityMbpsInput(c, &s.qualityMbps, enabled)
			ui.Text(c, "Mbps").FontSize(11).TextColor(colTxt2).NoWrap()
		})
		if enabled && !valid {
			ui.Text(c, qualityInputError).FontSize(10).TextColor(colQualityError)
		} else {
			sessOptionsNote(c, qualityInputHint)
		}
		ui.Text(c, "帧率").FontSize(11).TextColor(colTxt2)
		ui.Grid(c).Columns(4).Gap(5).Children(func() {
			for _, rate := range sessionFrameRates {
				qualityChip(c, rate.label, s.qualityDraftFPS == rate.fps, enabled && extended && s.fpsSupported(rate.fps), func() { s.qualityDraftFPS = rate.fps })
			}
		})
		if s.QualitySettings {
			ui.Text(c, "色彩").FontSize(11).TextColor(colTxt2)
			ui.Row(c).FillWidth().Wrap().Gap(5).Children(func() {
				for _, mode := range sessionColors {
					qualityChip(c, mode.label+" · "+mode.detail, s.qualityDraftColor == mode.color, enabled && extended, func() { s.qualityDraftColor = mode.color })
				}
			})
			if s.qualityDraftColor != 0 {
				sessOptionsNote(c, "当前采集与编码为 8 位 NV12；被控端未启用真彩/HDR 时会自动回落到常规色彩。")
			}
		}
		if s.QualityBusy {
			sessOptionsNote(c, "正在调整画质，请稍候…")
		}
		if s.QualityNotice != "" {
			sessOptionsNote(c, s.QualityNotice)
		}
	})
}

func (s *Session) optionsDisplaySection(c *ui.Context) {
	sessOptionsHeader(c, "画面", "立即生效 · 仅本机")
	ui.Text(c, "分辨率缩放").FontSize(11).TextColor(colTxt2)
	sel := int(s.videoScale)
	seg := ui.Segmented(c, &sel, sessionScaleLabels...).FillEqually()
	if seg.Changed() && sel >= 0 && sel < len(sessionScaleLabels) {
		s.setVideoScale(sessionScale(sel))
	}
	full := s.IsFullscreen != nil && s.IsFullscreen()
	sessOptionsSwitch(c, "全屏", &full, s.OnFullscreen == nil, func() {
		if s.OnFullscreen != nil {
			s.OnFullscreen()
		}
	})
	bar := !s.controlBarHidden
	sessOptionsSwitch(c, "显示远控工具条", &bar, false, func() {
		s.controlBarHidden = !bar
	})
	stats := s.ShowStats
	sessOptionsSwitch(c, "显示统计球", &stats, false, func() {
		s.ShowStats = stats
	})
}

func (s *Session) optionsInputSection(c *ui.Context) {
	sessOptionsHeader(c, "交互", "完整桌面 · 由远端处理输入法")
	ui.Text(c, "鼠标模式").FontSize(11).TextColor(colTxt2)
	mouseDisabled := s.OnCaptureMouse == nil || s.ViewOnly || s.Ended
	sel := int(s.mouse.policy)
	seg := ui.Segmented(c, &sel, mousePolicies...).FillEqually().Disabled(mouseDisabled)
	if seg.Changed() && !mouseDisabled {
		s.setMousePolicy(mousePolicy(sel))
	}
	switch {
	case mouseDisabled:
		sessOptionsNote(c, "当前会话不可控制鼠标")
	case s.mouse.policy == mouseDesktop:
		sessOptionsNote(c, "始终使用桌面指针，适合办公和需要点击定位的游戏。")
	case s.mouse.policy == mouseGame:
		sessOptionsNote(c, "单击画面捕获相对移动，按 Shift + Esc 释放鼠标。")
	case !s.mouse.supported:
		sessOptionsNote(c, "对端未提供视角状态，默认使用桌面指针。可手动选游戏。")
	default:
		sessOptionsNote(c, "跟随远端锁定与释放指针。游戏中按 Shift + Esc 可临时释放。")
	}
	clip := s.ClipboardSyncOn
	sessOptionsSwitch(c, "剪贴板同步", &clip, s.OnClipboardSync == nil || s.ViewOnly || s.Ended, func() {
		s.ClipboardSyncOn = clip
		s.OnClipboardSync(clip)
	})
	if s.OnClipboardSync == nil {
		sessOptionsNote(c, "当前客户端未接入剪贴板同步通道")
	}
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

func (s *Session) optionsFooter(c *ui.Context) {
	ui.Row(c).FillWidth().Height(32).Gap(8).Justify(ui.End).Children(func() {
		cancel := ui.ButtonBase(c.Key("options-cancel")).Width(84).Height(32).Radius(4).
			Background(colWhite).Border(1, colLine).Center().Label("取消").OnClick(s.closeOptionsPanel)
		cancel.Children(func() { ui.Text(c, "取消").FontSize(13).TextColor(colTxt).PassThrough() })
		_, valid := sessionQualityKbps(s.qualityMbps)
		canApply := valid && s.canEditQuality()
		apply := ui.ButtonBase(c.Key("options-apply")).Width(96).Height(32).Radius(4).
			Background(colBlueD).Center().Label("应用").Disabled(!canApply)
		if canApply {
			apply = apply.OnClick(s.applyOptionsPanel)
		}
		apply.Children(func() { ui.Text(c, "应用").FontSize(13).TextColor(colWhite).PassThrough() })
	})
}

var sessPinIcon = lineIcon(`<path d="M12 21v-4M8 3h8l-1 5 3 3v2H6v-2l3-3z"/>`)

// floatingBar is the control strip that survives fullscreen, where the
// session title bar is hidden. It hides while the options overlay is open.
func (s *Session) floatingBar(c *ui.Context) {
	if s.qualityOpen || s.controlBarHidden || s.mouse.captured {
		return
	}
	var info ui.Element
	full := !s.ControlBarVisible()
	ui.Row(c).Absolute().Left(0).Right(0).Bottom(10).Height(40).
		AlignItems(ui.Center).Justify(ui.Center).PassThrough().Children(func() {
		ui.Row(c).Height(36).Shrink(0).PaddingX(6).Gap(2).Radius(18).Background(colWhite).
			Border(1, colLine).Shadow(0, 8, 24, -6, colMenuShade).Cache().AlignItems(ui.Center).Children(func() {
			info = s.barButton(c, "连接信息", iconInfo, s.toggleSignal, false)
			if full && s.canChooseDisplay() {
				s.displayPickerButton(c.Key("full-display"), true)
			}
			if full && !s.ViewOnly && !s.Ended && s.OnAppWindows != nil {
				s.barButton(c, "独立窗口", appWindowIcon, s.OnAppWindows, false).Label("独立窗口")
			}
			s.barDivider(c)
			fullLabel := "全屏"
			if full {
				fullLabel = "退出全屏"
			}
			s.barButton(c, fullLabel, iconFullScreen, s.OnFullscreen, false)
			var pin, audio func()
			pinLabel := "窗口置顶"
			if s.SetAlwaysOnTop != nil && s.IsAlwaysOnTop != nil {
				pinned := s.IsAlwaysOnTop()
				if pinned {
					pinLabel = "取消置顶"
				}
				pin = func() { s.SetAlwaysOnTop(!pinned) }
			}
			s.barButton(c, pinLabel, sessPinIcon, pin, false)
			audioLabel := "静音远端声音"
			if s.AudioReady && s.OnAudioMute != nil && !s.Ended {
				if s.AudioMuted {
					audioLabel = "恢复远端声音"
				}
				audio = func() {
					s.AudioMuted = !s.AudioMuted
					s.OnAudioMute(s.AudioMuted)
				}
			}
			s.barButton(c, audioLabel, iconMicOff, audio, false)
			s.barDivider(c)
			s.barButton(c, "远控选项", iconSettings, s.openOptionsPanel, false)
			s.barButton(c, "断开连接", iconDisconnect, s.OnDisconnect, true)
		})
	})
	if full {
		info.Label("连接信息")
		s.signalPanel(c, info)
	}
}

func (s *Session) barDivider(c *ui.Context) {
	ui.Box(c).Width(1).Height(16).Shrink(0).Background(colLine)
}

// barButton renders a 32×32 icon button. It carries no label text so the
// tester's text matching keeps pointing at the title-bar controls.
func (s *Session) barButton(c *ui.Context, label string, icon *ui.SVG, action func(), danger bool) ui.Element {
	btn := ui.ButtonBase(c).Size(32, 32).Shrink(0).Radius(16).Tooltip(label).Disabled(action == nil)
	if label == "远控选项" {
		btn = btn.Label(label)
	}
	color := colSessTitle
	if action != nil {
		btn = btn.OnClick(action)
		if btn.Hovered() {
			if danger {
				btn = btn.Background(ui.RGB(0xE8, 0x11, 0x23))
				color = colWhite
			} else {
				btn = btn.Background(colSessHover)
			}
		}
	} else {
		color = colSessFaint
	}
	btn.Children(func() { chromeIcon(c, icon, 16, color) })
	return btn
}
