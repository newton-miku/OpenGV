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

func (s *Session) qualityMenu(sub *ui.Menu) {
	mode, current, _ := s.qualitySummary()
	sub.Item("画质模式").Trailing(mode).Disabled(true)
	sub.Item("当前画质").Trailing(current).Disabled(true)
	if sub.Item("远控选项…").Chosen() {
		s.openOptionsPanel()
	}
	sub.Submenu("高级设置", s.advancedQualityMenu)
}

func (s *Session) advancedQualityMenu(sub *ui.Menu) {
	if sub.Item("查看实时画质").Chosen() {
		s.openConnectionInfo()
	}
	enabled := s.canEditQuality()
	kbps, fps := s.qualityRequestBase()
	for _, preset := range sessionQualityPresets {
		current := kbps == preset.kbps
		selectable := enabled && (!current || s.QualityNotice != "")
		item := sub.Item(preset.label).Trailing(preset.detail).Radio(current).Disabled(!selectable)
		if item.Chosen() && selectable {
			s.requestPicture(preset.kbps, fps, s.QualityColor)
		}
	}
	if s.QualityControl && s.QualitySettings {
		change := enabled && s.hasExtendedQuality() && proto.ValidQualityKbps(uint32(kbps))
		sub.Separator()
		sub.Submenu("帧率", func(f *ui.Menu) {
			for _, rate := range sessionFrameRates {
				selectable := change && (fps != rate.fps || s.QualityNotice != "")
				item := f.Item(rate.label).Radio(fps == rate.fps).Disabled(!selectable)
				if item.Chosen() && selectable {
					s.requestPicture(kbps, rate.fps, s.QualityColor)
				}
			}
		})
		sub.Submenu("色彩", func(col *ui.Menu) {
			for _, mode := range sessionColors {
				label := mode.label + " · " + mode.detail
				selectable := change && s.QualityColor != mode.color
				item := col.Item(label).Radio(s.QualityColor == mode.color).Disabled(!selectable)
				if item.Chosen() && selectable {
					s.requestPicture(kbps, fps, mode.color)
				}
			}
		})
	}
	requested, target, received, relay := s.qualityReadings()
	sub.Item("期望设置").Trailing(requested).Disabled(true)
	sub.Item("编码目标").Trailing(target).Disabled(true)
	sub.Item("实测接收").Trailing(received).Disabled(true)
	if relay != "" {
		sub.Item(relayCapLabel).Trailing(relay).Disabled(true)
	}
	if s.QualityBusy {
		sub.Item("正在调整画质…").Disabled(true)
	}
	if s.QualityNotice != "" {
		sub.Item(s.QualityNotice).Disabled(true)
	}
}
