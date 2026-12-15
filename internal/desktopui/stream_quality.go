package desktopui

import (
	"fmt"
	"slices"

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

func qualityChip(c *ui.Context, label string, active, enabled bool, onClick func()) {
	bg, fg, border := colField, colTxt2, colLine
	if active {
		bg, fg, border = colBluePale, ui.RGB(0x1D, 0x52, 0xA6), colBlueD
	}
	if !enabled {
		fg = colTxt3
	}
	btn := ui.ButtonBase(c.Key(label)).Height(28).PaddingX(8).Shrink(0).Radius(6).Center().
		Selected(active).Background(bg).Border(1, border).Label(label).Disabled(!enabled)
	if enabled {
		btn = btn.OnClick(onClick)
	}
	btn.Children(func() { ui.Text(c, label).FontSize(11).TextColor(fg).NoWrap().PassThrough() })
}

// qualityTierChip shows a preset's bitrate and cadence under its name, so
// every tier states what it sends without a per-row caption.
func qualityTierChip(c *ui.Context, label, detail string, active, enabled bool, onClick func()) {
	bg, fg, border := colField, colTxt2, colLine
	if active {
		bg, fg, border = colBluePale, ui.RGB(0x1D, 0x52, 0xA6), colBlueD
	}
	detailColor := colTxt3
	if !enabled {
		fg, detailColor = colTxt3, colTxt3
	}
	btn := ui.ButtonBase(c.Key(label)).Height(40).PaddingX(6).Radius(6).Center().
		Selected(active).Background(bg).Border(1, border).Label(label + " " + detail).Disabled(!enabled)
	if enabled {
		btn = btn.OnClick(onClick)
	}
	btn.Children(func() {
		ui.Column(c).Gap(1).Center().Children(func() {
			ui.Text(c, label).FontSize(11).TextColor(fg).NoWrap().PassThrough()
			ui.Text(c, detail).FontSize(9).TextColor(detailColor).NoWrap().PassThrough()
		})
	})
}

func qualityMbpsInput(c *ui.Context, value *string, enabled bool) ui.Element {
	_, valid := sessionQualityKbps(*value)
	border := colLine
	if enabled && !valid {
		border = colQualityError
	}
	return ui.TextInputBase(c.Key("mbps"), value).Width(100).Height(30).PaddingX(8).Radius(6).
		Background(colWhite).Border(1, border).Label(qualityInputLabel).Description(qualityInputHint).
		Placeholder("例如 12.5").FontSize(12).TextColor(colTxt).ReadOnly(!enabled).Disabled(!enabled).Invalid(enabled && !valid)
}

var colQualityError = ui.RGB(0xBA, 0x31, 0x29)

func (a *App) streamQualitySettings(c *ui.Context) {
	if a.StreamQualityUnavailable {
		ui.Column(c).FillWidth().Padding(12, 8).Gap(5).AlignItems(ui.Stretch).Children(func() {
			ui.Text(c, "沿用被控端画质").FontSize(14).Bold().TextColor(colTxt)
			ui.Text(c, hostQualityHint).FontSize(12).TextColor(colTxt2)
		})
		return
	}
	a.initStreamDraft()
	d := &a.streamDraft
	explicit := a.OnStreamQuality != nil
	legacy := !explicit && a.OnSettingsChange != nil && a.Settings.QualityKbps == 0
	clearFeedback := func() { d.feedback, d.failed = "", false }
	ui.Column(c).FillWidth().Padding(12, 8).Gap(6).AlignItems(ui.Stretch).Children(func() {
		ui.Text(c, "手动画质").FontSize(14).Bold().TextColor(colTxt)
		if explicit {
			ui.Text(c, "选择帧率和码率后点应用，下次控制时才使用。返回常规不会保存改动。").FontSize(11).TextColor(colTxt2)
		}
		kbps, valid := sessionQualityKbps(d.mbps)
		ui.Row(c).FillWidth().Wrap().Gap(6).Children(func() {
			for i, p := range sessionQualityPresets {
				qualityChip(c, p.label+" "+p.detail, valid && kbps == p.kbps, explicit || legacy, func() {
					d.mbps = sessionMbpsText(p.kbps)
					clearFeedback()
					if legacy {
						a.Settings.Quality = i
						a.settingsChanged()
					}
				})
			}
		})
		ui.Row(c).FillWidth().Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "自定义码率").FontSize(11).TextColor(colTxt2).NoWrap()
			if qualityMbpsInput(c, &d.mbps, explicit).Changed() {
				clearFeedback()
			}
			ui.Text(c, "Mbps").FontSize(11).TextColor(colTxt2).NoWrap()
		})
		if explicit && !valid {
			ui.Text(c, qualityInputError).FontSize(10).TextColor(colQualityError)
		} else {
			ui.Text(c, qualityInputHint).FontSize(10).TextColor(colTxt2)
		}
		ui.Text(c, "帧率").FontSize(11).TextColor(colTxt)
		ui.Row(c).FillWidth().Wrap().Gap(6).Children(func() {
			for _, rate := range sessionFrameRates[1:] {
				fps := rate.fps
				qualityChip(c, fmt.Sprintf("%d FPS", fps), d.fps == fps, explicit || (legacy && (fps == 30 || fps == 60)), func() {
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
			ui.Row(c.Key("actions")).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
				btn := ui.ButtonBase(c.Key("apply")).Height(30).PaddingX(12).Shrink(0).Radius(6).Center().
					Background(colBlueD).Label(streamApplyLabel).Disabled(!canApply)
				if canApply {
					btn = btn.OnClick(a.applyStreamQuality)
				}
				btn.Children(func() { ui.Text(c, streamApplyLabel).FontSize(11).TextColor(colWhite).NoWrap().PassThrough() })
				a.restoreQualityButton(c.Key("restore-auto"))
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
			ui.Text(c, note).FontSize(10).TextColor(color)
			ui.Text(c, "高刷档位需被控端显示器与编码器支持；超出实际能力时按真实生效的帧率运行。").FontSize(10).TextColor(colTxt2)
			ui.Text(c, "中转连接遵循服务器带宽上限；实际目标以被控端确认为准。").FontSize(10).TextColor(colTxt2)
		}
	})
}
