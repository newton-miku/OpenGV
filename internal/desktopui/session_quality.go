package desktopui

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"opengv/internal/proto"
)

type sessionQualityPreset struct {
	label, detail string
	kbps          int32
}

var sessionQualityPresets = []sessionQualityPreset{
	{label: "原画", detail: "30M", kbps: 30000},
	{label: "超清", detail: "14M", kbps: 14000},
	{label: "高清", detail: "8M", kbps: 8000},
	{label: "流畅", detail: "4M", kbps: 4000},
}

var sessionAdaptationPolicies = [...]struct {
	label, detail string
	policy        string
}{
	{label: "帧率优先", detail: "保持流畅", policy: "FrameRate"},
	{label: "均衡", detail: "自动调整", policy: "Balanced"},
	{label: "画质优先", detail: "保持清晰", policy: "Quality"},
}

const relayCapLabel = "中转受限 · 服务器上限"

func sessionQualityBitrate(kbps int32) string {
	if kbps <= 0 {
		return "—"
	}
	return sessionMbpsText(kbps) + " Mbps"
}

func (s *Session) qualityReadings() (requested, target, received, relay string) {
	requested = "未指定"
	if s.QualityDesiredKbps > 0 {
		requested = sessionQualityBitrate(s.QualityDesiredKbps)
		if s.QualityDesiredFPS > 0 {
			requested += fmt.Sprintf(" · %d FPS", s.QualityDesiredFPS)
		} else if s.QualitySettings {
			requested += " · 跟随被控端"
		}
	}
	target = "尚未确认"
	if !s.Ended && (s.QualityAppliedKbps > 0 || s.QualityAppliedFPS > 0) {
		target = sessionQualityBitrate(s.QualityAppliedKbps)
		if s.QualityAppliedFPS > 0 {
			target += fmt.Sprintf(" · %d FPS", s.QualityAppliedFPS)
		} else {
			target += " · 帧率未确认"
		}
	}
	stats := s.currentStats()
	received = sessDash(stats.Bitrate) + " · 解码 " + sessDash(stats.FPS)
	if !s.Ended && s.RelayMaxKbps > 0 {
		relay = sessionQualityBitrate(s.RelayMaxKbps)
	}
	return
}

// qualitySummary distinguishes an automatic recommendation or a manual request from
// what was actually received. An encoder ACK is useful without samples, but is not a measurement.
func (s *Session) qualitySummary() (mode, current, note string) {
	if s.Ended {
		return "已结束", "会话已结束", "已停止更新画质读数。"
	}
	switch {
	case s.ViewOnly:
		mode, note = "仅观看", "这里只看画面，不会向对方发送画质调整。"
	case s.QualityAutomatic:
		mode, note = "自动推荐", s.QualityAutoReason
		if note == "" {
			note = "正在按设备和网络选择画质，无需手动调整。"
		}
	case s.QualityDesiredKbps > 0:
		mode, note = "手动设置", "已指定本次画质，实际画面以收到的数据为准。"
	default:
		mode, note = "跟随被控端", "没有指定本次画质，先按对方设置显示。"
	}
	stats := s.currentStats()
	var samples []string
	if fps := strings.TrimSpace(stats.FPS); fps != "" && fps != "—" {
		samples = append(samples, "解码 "+fps)
	}
	if bitrate := strings.TrimSpace(stats.Bitrate); bitrate != "" && bitrate != "—" {
		samples = append(samples, "接收 "+bitrate)
	}
	switch {
	case len(samples) != 0:
		current = strings.Join(samples, " · ")
	case s.QualityAppliedKbps > 0 || s.QualityAppliedFPS > 0:
		_, target, _, _ := s.qualityReadings()
		current = "已确认目标：" + target + "（尚无接收读数）"
	default:
		current = "等待对方确认或收到画面"
	}
	if s.Preview {
		current = "演示 · " + current
	}
	return
}

// The menu is for one-click actions. Keep the full requested/confirmed/
// measured breakdown in the options dialog, not in a second nested editor.
func (s *Session) qualityMenu(sub *ui.Menu, layout sessionControlLayout) {
	mode, current, note := s.qualitySummary()
	sub.Item("当前画质").Trailing(mode).Disabled(true)
	enabled := s.canEditQuality()
	kbps, fps := s.qualityRequestBase()
	if s.hasExtendedQuality() && s.OnAutomaticQuality != nil && !s.ViewOnly && !s.Ended {
		sub.Item("自动推荐").Radio(s.QualityAutomatic).Disabled(!enabled).
			Tooltip("根据设备和网络自动调整，本次会话生效").OnClick(action(func() {
			if s.canRestoreAuto() && !s.QualityAutomatic {
				s.OnAutomaticQuality("Balanced")
			}
		}))
		layout.choices(sub, "适应策略", len(sessionAdaptationPolicies), true, func(pol *ui.Menu) {
			for _, p := range sessionAdaptationPolicies {
				active := s.QualityAutomatic && (s.AdaptationPolicy == p.policy || s.AdaptationPolicy == "" && p.policy == "Balanced")
				pol.Item(p.label).Trailing(p.detail).Radio(active).Disabled(!enabled).OnClick(action(func() {
					if !active && s.canRestoreAuto() {
						s.OnAutomaticQuality(p.policy)
					}
				}))
			}
		}).Tooltip("选择策略即恢复自动调整")
	}
	sub.Separator()
	for _, preset := range sessionQualityPresets {
		selected := !s.QualityAutomatic && kbps == preset.kbps
		selectable := enabled && (!selected || s.QualityNotice != "")
		sub.Item(preset.label).Trailing(preset.detail).Radio(selected).Disabled(!selectable).OnClick(action(func() {
			_, fps := s.qualityRequestBase()
			s.requestPicture(preset.kbps, fps, s.QualityColor)
		}))
	}
	if s.hasExtendedQuality() {
		change := enabled && proto.ValidQualityKbps(uint32(kbps))
		sub.Separator()
		layout.choices(sub, "帧率", len(sessionFrameRates), true, func(f *ui.Menu) {
			for _, rate := range sessionFrameRates {
				selected := !s.QualityAutomatic && fps == rate.fps
				selectable := change && s.fpsSupported(rate.fps) && (!selected || s.QualityNotice != "")
				it := f.Item(rate.label).Radio(selected).Disabled(!selectable)
				if !s.fpsSupported(rate.fps) {
					it.Tooltip(s.qualityCeilingNote())
				}
				it.OnClick(action(func() {
					if s.hasExtendedQuality() && s.fpsSupported(rate.fps) {
						kbps, _ := s.qualityRequestBase()
						s.requestPicture(kbps, rate.fps, s.QualityColor)
					}
				}))
			}
		})
		layout.choices(sub, "色彩", len(sessionColors), true, func(col *ui.Menu) {
			for _, item := range sessionColors {
				selectable := change && s.QualityColor != item.color
				col.Item(item.label).Trailing(item.detail).Radio(s.QualityColor == item.color).
					Disabled(!selectable).OnClick(action(func() {
					if s.hasExtendedQuality() {
						kbps, fps := s.qualityRequestBase()
						s.requestPicture(kbps, fps, item.color)
					}
				}))
			}
		})
	}
	if s.RelayMaxKbps > 0 && !s.Ended {
		sub.Item("中转上限").Trailing(sessionQualityBitrate(s.RelayMaxKbps)).Disabled(true)
	}
	if s.QualityBusy {
		sub.Item("正在调整画质…").Disabled(true)
	} else if s.QualityNotice != "" {
		sub.Item(s.QualityNotice).Disabled(true)
	}
	sub.Separator()
	// MyGo rebuilds from the first changed row, closing its later
	// submenus. Keep changing readings after all the choice openers.
	sub.Item("查看实时画质").Tooltip(current + " · " + note).OnClick(action(s.openConnectionInfo))
}
