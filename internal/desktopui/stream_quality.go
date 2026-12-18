package desktopui

import (
	"fmt"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"opengv/internal/desktopcore"
	"opengv/internal/proto"
)

const (
	qualityInputLabel = "自定义码率（Mbps）"
	qualityInputHint  = "1–200 Mbps，最多三位小数，例如 12.5。"
	qualityInputError = "请输入 1–200 Mbps 的十进制数，最多三位小数。"
	streamApplyLabel  = "应用画质偏好"
	streamFollowLabel = "恢复自动推荐"
)

// The same app may return to the caller's legacy preset and FPS after using
// an explicit pair. Never replace those defaults with the last 90/144 FPS edit.
type streamQualityBaseline struct {
	quality, fps int
}

type streamQualityDraft struct {
	ready    bool
	mbps     string
	fps      int32
	feedback string
	failed   bool
}

func streamPreferenceFPS(fps int32) bool {
	return slices.Contains(desktopcore.FrameRateTiers(), fps)
}

// SetStreamQuality hydrates an explicitly saved pair, without writing it or
// affecting an unsaved legacy default. Invalid/partial pairs are ignored.
func (a *App) SetStreamQuality(kbps, fps int32) {
	if !proto.ValidQualityKbps(uint32(kbps)) || !streamPreferenceFPS(fps) {
		return
	}
	if a.streamDraft.ready && a.Settings.QualityKbps == kbps && a.Settings.Fps == int(fps) {
		return
	}
	if a.Settings.QualityKbps == 0 {
		a.streamLegacy = &streamQualityBaseline{quality: a.Settings.Quality, fps: a.Settings.Fps}
	}
	a.Settings.QualityKbps, a.Settings.Fps = kbps, int(fps)
	for i, preset := range sessionQualityPresets {
		if kbps == preset.kbps {
			a.Settings.Quality = i
			break
		}
	}
	a.streamDraft = streamQualityDraft{ready: true, mbps: sessionMbpsText(kbps), fps: fps}
}

func (a *App) initStreamDraft() {
	if a.streamDraft.ready {
		return
	}
	kbps := a.Settings.QualityKbps
	if kbps == 0 && a.Settings.Quality >= 0 && a.Settings.Quality < len(sessionQualityPresets) {
		kbps = sessionQualityPresets[a.Settings.Quality].kbps
	}
	a.streamDraft = streamQualityDraft{ready: true, mbps: sessionMbpsText(kbps), fps: int32(a.Settings.Fps)}
}

func (a *App) applyStreamQuality() {
	d := &a.streamDraft
	kbps, ok := sessionQualityKbps(d.mbps)
	if a.StreamQualityUnavailable || !ok || !streamPreferenceFPS(d.fps) || a.OnStreamQuality == nil ||
		(kbps == a.Settings.QualityKbps && int(d.fps) == a.Settings.Fps) {
		return
	}
	if err := a.OnStreamQuality(kbps, d.fps); err != nil {
		d.feedback, d.failed = "保存失败，仍使用原设置："+err.Error(), true
		return
	}
	a.SetStreamQuality(kbps, d.fps)
	d.feedback, d.failed = "已保存，将用于下次控制会话。", false
}

func (a *App) followHostQuality() {
	if a.StreamQualityUnavailable || a.Settings.QualityKbps == 0 || a.OnFollowHostQuality == nil {
		return
	}
	if err := a.OnFollowHostQuality(); err != nil {
		a.streamDraft.feedback, a.streamDraft.failed = "恢复失败，仍使用已保存的偏好："+err.Error(), true
		return
	}
	a.Settings.QualityKbps = 0
	if previous := a.streamLegacy; previous != nil {
		a.Settings.Quality, a.Settings.Fps = previous.quality, previous.fps
	}
	a.streamLegacy, a.streamDraft = nil, streamQualityDraft{}
	a.initStreamDraft()
	a.streamDraft.feedback = "已恢复自动推荐，下次控制时生效。"
}

func qualityChip(label string, active, enabled bool, onClick func()) {
	bg, fg, border := colField, colTxt2, colLine
	if active {
		bg, fg, border = colBluePale, s.RGB(0x1D, 0x52, 0xA6), colBlueD
	}
	if !enabled {
		fg = colTxt3
	}
	btn := ui.ButtonBase().Key(label).Style(s.Height(28), s.Padding(0, 8, 0, 8), s.NoShrink(true), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.Background(bg), s.BorderWidth(1), s.BorderColor(border)).Selected(active).Label(label).Disabled(!enabled)
	if enabled {
		btn = btn.OnClick(action(onClick))
	}
	btn.Children(func() { ui.Text(label).Style(s.FontSize(11), s.TextColor(fg), s.NoWrap(true)).PassThrough(true) })
}

// qualityTierChip shows a preset's bitrate and cadence under its name, so
// every tier states what it sends without a per-row caption.
func qualityTierChip(label, detail string, active, enabled bool, onClick func()) {
	bg, fg, border := colField, colTxt2, colLine
	if active {
		bg, fg, border = colBluePale, s.RGB(0x1D, 0x52, 0xA6), colBlueD
	}
	detailColor := colTxt3
	if !enabled {
		fg, detailColor = colTxt3, colTxt3
	}
	btn := ui.ButtonBase().Key(label).Style(s.Height(40), s.Padding(0, 6, 0, 6), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.Background(bg), s.BorderWidth(1), s.BorderColor(border)).Selected(active).Label(label + " " + detail).Disabled(!enabled)
	if enabled {
		btn = btn.OnClick(action(onClick))
	}
	btn.Children(func() {
		ui.Column().Style(s.Gap(1), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			ui.Text(label).Style(s.FontSize(11), s.TextColor(fg), s.NoWrap(true)).PassThrough(true)
			ui.Text(detail).Style(s.FontSize(9), s.TextColor(detailColor), s.NoWrap(true)).PassThrough(true)
		})
	})
}

func qualityMbpsInput(value *string, enabled bool) ui.Element {
	text := editSignal(value)
	invalid := ui.NewMemo(func() bool {
		_, valid := sessionQualityKbps(text.Get())
		return enabled && !valid
	})
	return ui.TextInputBase(text).Placeholder("例如 12.5").ReadOnly(!enabled).
		OnChange(func() { *value = text.Peek() }).
		Key("mbps").Style(s.Width(100), s.Height(30), s.Padding(0, 8), s.Radius(6), s.Background(colWhite),
		s.BorderWidth(1), s.BorderColor(colLine), s.When(invalid, s.BorderColor(colQualityError)),
		s.FontSize(12), s.TextColor(colTxt)).
		Label(qualityInputLabel).Description(qualityInputHint).Disabled(!enabled).Invalid(invalid)
}

var colQualityError = s.RGB(0xBA, 0x31, 0x29)

func (a *App) streamQualitySettings() {
	if a.StreamQualityUnavailable {
		ui.Column().Style(s.Width(s.Fill), s.Padding(12, 8), s.Gap(5), s.Align(s.Stretch)).Children(func() {
			ui.Text("沿用被控端画质").Style(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(colTxt))
			ui.Text(hostQualityHint).Style(s.FontSize(12), s.TextColor(colTxt2))
		})
		return
	}
	a.initStreamDraft()
	d := &a.streamDraft
	explicit := a.OnStreamQuality != nil
	legacyMode := func() bool { return !explicit && a.OnSettingsChange != nil && a.Settings.QualityKbps == 0 }
	clearFeedback := func() { d.feedback, d.failed = "", false }
	ui.Column().Style(s.Width(s.Fill), s.Padding(12, 8), s.Gap(6), s.Align(s.Stretch)).Children(func() {
		ui.Text("手动画质").Style(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(colTxt))
		if explicit {
			ui.Text("选择帧率和码率后点应用，下次控制时才使用。返回常规不会保存改动。").Style(s.FontSize(11), s.TextColor(colTxt2))
		}
		appSection(func() {
			legacy := legacyMode()
			kbps, valid := sessionQualityKbps(d.mbps)
			ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6)).Children(func() {
				for i, p := range sessionQualityPresets {
					qualityChip(p.label+" "+p.detail, valid && kbps == p.kbps, explicit || legacy, func() {
						d.mbps = sessionMbpsText(p.kbps)
						clearFeedback()
						if legacy {
							a.Settings.Quality = i
							a.settingsChanged()
						}
					})
				}
			})
		})

		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text("自定义码率").Style(s.FontSize(11), s.TextColor(colTxt2), s.NoWrap(true))
			field := qualityMbpsInput(&d.mbps, explicit)
			field.OnChange(action(clearFeedback))
			ui.Text("Mbps").Style(s.FontSize(11), s.TextColor(colTxt2), s.NoWrap(true))
		})
		appSection(func() {
			legacy := legacyMode()
			kbps, valid := sessionQualityKbps(d.mbps)
			if explicit && !valid {
				ui.Text(qualityInputError).Style(s.FontSize(10), s.TextColor(colQualityError))
			} else {
				ui.Text(qualityInputHint).Style(s.FontSize(10), s.TextColor(colTxt2))
			}
			ui.Text("帧率").Style(s.FontSize(11), s.TextColor(colTxt))
			ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6)).Children(func() {
				for _, rate := range sessionFrameRates[1:] {
					fps := rate.fps
					qualityChip(fmt.Sprintf("%d FPS", fps), d.fps == fps, explicit || (legacy && (fps == 30 || fps == 60)), func() {
						d.fps = fps
						clearFeedback()
						if legacy {
							a.Settings.Fps = int(fps)
							a.settingsChanged()
						}
					})
				}
			})
			if explicit || a.Settings.QualityKbps > 0 {
				canApply := explicit && valid && streamPreferenceFPS(d.fps) && (a.Settings.QualityKbps != kbps || a.Settings.Fps != int(d.fps))
				ui.Row().Key("actions").Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6), s.Align(s.Center)).Children(func() {
					btn := ui.ButtonBase().Key("apply").Style(s.Height(30), s.Padding(0, 12, 0, 12), s.NoShrink(true), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.Background(colBlueD)).Label(streamApplyLabel).Disabled(!canApply)
					if canApply {
						btn = btn.OnClick(action(a.applyStreamQuality))
					}
					btn.Children(func() {
						ui.Text(streamApplyLabel).Style(s.FontSize(11), s.TextColor(colWhite), s.NoWrap(true)).PassThrough(true)
					})
					a.restoreQualityButton()
				})
				note, color := d.feedback, colTxt2
				if d.failed {
					color = colQualityError
				}
				if note == "" {
					if a.Settings.QualityKbps > 0 {
						note = fmt.Sprintf("已保存：%s Mbps · %d FPS", sessionMbpsText(a.Settings.QualityKbps), a.Settings.Fps)
					} else {
						note = "未指定手动画质，连接时自动推荐。"
					}
				}
				ui.Text(note).Style(s.FontSize(10), s.TextColor(color))
				ui.Text("高刷档位需被控端显示器与编码器支持；超出实际能力时按真实生效的帧率运行。").Style(s.FontSize(10), s.TextColor(colTxt2))
				ui.Text("中转连接遵循服务器带宽上限；实际目标以被控端确认为准。").Style(s.FontSize(10), s.TextColor(colTxt2))
			}
		})

	})
}
