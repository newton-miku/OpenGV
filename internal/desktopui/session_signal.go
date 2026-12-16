package desktopui

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
)

// NetworkSignal describes a measured sample, not a transport type. In
// particular a relay can be fast and a direct connection can be slow.
type NetworkSignal uint8

const (
	SignalUnknown NetworkSignal = iota
	SignalLowDelay
	SignalElevatedDelay
	SignalHighDelay
	SignalFrameLoss
	SignalHighFrameLoss
)

func (s *Session) signalStatus() (string, ui.Color, int) {
	switch {
	case s.Ended:
		return "已断开", colSessFaint, 0
	case s.Preview:
		return sessionDemoMetrics, colSessFaint, 0
	case s.Conn.Transport == SessionTransportUnavailable:
		return SessionTransportUnavailable, colSessFaint, 0
	case strings.TrimSpace(s.Conn.Transport) == "":
		return "等待连接", colSessFaint, 0
	}
	warn, poor := ui.RGB(0xB1, 0x62, 0x06), ui.RGB(0xD2, 0x3B, 0x37)
	switch s.Stats.Network {
	case SignalLowDelay:
		return "低延迟", ui.RGB(0x00, 0x82, 0x64), 3
	case SignalElevatedDelay:
		return "延迟偏高", warn, 2
	case SignalHighDelay:
		return "延迟高", poor, 1
	case SignalFrameLoss:
		return "组帧有丢失", warn, 2
	case SignalHighFrameLoss:
		return "组帧丢失较多", poor, 1
	}
	return "暂无测量", colSessFaint, 0
}

func (s *Session) signalBars(c *ui.Context) {
	_, tone, lit := s.signalStatus()
	for i, height := range [...]float32{4, 7, 10} {
		ink := tone
		if lit > 0 && i >= lit {
			ink = ui.RGBA(0x49, 0x50, 0x58, 0.24)
		}
		ui.Box(c).Size(2, height).Radius(1).Background(ink).PassThrough()
	}
}

// Keep the three useful readings and the HUD switch one click away, even
// for a long display name or a detailed ICE route. Only details scroll.
func (s *Session) signalPanel(c *ui.Context, anchor ui.Element) {
	panel := ui.PopoverBase(c, anchor, &s.open, func(p ui.Element) {
		w, h := c.Size()
		pad, space, strip, toggle := float32(14), float32(9), float32(54), float32(40)
		if h < 350 {
			pad, space, strip, toggle = 9, 4, 44, 32
		}
		p.Width(min(312, max(1, w-12))).Height(min(380, max(1, h-SessionTitleBarHeight-8))).Radius(10).Background(colWhite).Border(1, colLine).
			Shadow(0, 12, 30, -10, colMenuShade).Children(func() {
			ui.Column(c).Fill().Padding(pad).AlignItems(ui.Stretch).Children(func() {
				stats := s.currentStats()
				label, tone, _ := s.signalStatus()
				ui.Row(c).FillWidth().Height(20).Shrink(0).AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Text(c, "连接信息").FontSize(13).Bold().TextColor(colTxt).SingleLine()
					ui.Spacer(c)
					ui.Box(c).Size(6, 6).Radius(3).Background(tone)
					ui.Text(c, label).FontSize(11).TextColor(tone).SingleLine()
				})
				ui.Box(c).Height(space).Shrink(0)
				ui.Row(c).FillWidth().Height(strip).Shrink(0).AlignItems(ui.Center).Radius(6).Background(colField).Children(func() {
					signalNumber(c, "往返延迟", stats.RTT)
					if stats.PresentFPS != "" {
						signalNumber(c, "呈现帧率", stats.PresentFPS)
					} else {
						signalNumber(c, "解码帧率", stats.FPS)
					}
					signalNumber(c, "接收码率", stats.Bitrate)
				})
				if !s.Ended {
					ui.Row(c).FillWidth().Height(toggle).Shrink(0).AlignItems(ui.Center).Children(func() {
						ui.Text(c, "显示网络状态").FontSize(11).TextColor(colTxt).SingleLine()
						ui.Spacer(c)
						switchControl(c, "切换网络状态显示", s.ShowStats, func() { s.setStatsVisible(!s.ShowStats) })
					})
				}
				ui.Box(c).Height(1).Shrink(0).Background(colLine)
				ui.Box(c).Height(8).Shrink(0)
				ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
					ui.Column(c).FillWidth().Padding(0, 10, 0, 0).Children(func() {
						s.signalTrend(c, h < 270)
						traffic := stats.videoTraffic()
						if s.Preview || traffic == "" || h < 270 {
							sessSection(c, "连接")
						} else {
							sessInfoRow(c, "视频接收", traffic)
						}
						for _, f := range s.connectionFields() {
							sessInfoRow(c, f[0], f[1])
						}
						if !s.Preview && h < 270 && traffic != "" {
							sessInfoRow(c, "视频接收", traffic)
						}
						ui.Box(c).Height(10).Shrink(0)
						section := "实时统计"
						if s.Ended {
							section = "统计已停止"
						} else if s.Preview {
							section = "演示统计"
						}
						sessSection(c, section)
						sessInfoRow(c, "采集 / 编码", sessDash(stats.CaptureFPS)+" / "+sessDash(stats.EncodeFPS))
						sessInfoRow(c, "接收帧率", stats.ReceiveFPS)
						sessInfoRow(c, "解码帧率", stats.FPS)
						if stats.DecodeQueueP95 != "" {
							sessInfoRow(c, "解码排队 P95", stats.DecodeQueueP95)
						}
						sessInfoRow(c, "解码耗时", stats.DecodeMS)
						sessInfoRow(c, "绘制帧率", stats.DrawFPS)
						sessInfoRow(c, "DXGI 呈现帧率", stats.PresentFPS)
						if stats.PresentFPS != "" && !s.Preview {
							sessInfoRow(c, "呈现间隔 P95", stats.PresentGapP95)
							sessInfoRow(c, "最长呈现间隔", stats.PresentGapMax)
						}
						sessInfoRow(c, "队列丢弃", stats.QueueDrops)
						sessInfoRow(c, "画面提交帧率", stats.SubmitFPS)
						sessInfoRow(c, "待提交帧替换", stats.CoalescedFPS)
						for _, f := range stats.qualityFields() {
							sessInfoRow(c, f[0], f[1])
						}
						ui.Text(c, "提交指位图更新，呈现不代表屏幕刷新率。").FontSize(10).TextColor(colTxt2).SingleLine()
						if !s.Preview && !s.Ended && stats.VideoWriteP95 != "" {
							ui.Box(c).Height(10).Shrink(0)
							sessSection(c, "被控端视频 · 近 3 秒")
							if stats.CaptureWriteP95 != "" {
								sessInfoRow(c, "采集后至写完 P95", stats.CaptureWriteP95)
							}
							sessInfoRow(c, "分片发送 P95", stats.VideoWriteP95)
							ui.Text(c, "含发送节奏等待，不含网络传输与显示。").FontSize(10).TextColor(colTxt2).SingleLine()
						}
						if !s.ViewOnly && !s.Preview && !s.Ended && s.panelInputWait != "" && s.panelInputWrite != "" {
							ui.Box(c).Height(10).Shrink(0)
							sessSection(c, "本机输入 · 打开前的 3 秒采样")
							sessInfoRow(c, "输入排队 P95", s.panelInputWait)
							sessInfoRow(c, "输入写出 P95", s.panelInputWrite)
							ui.Text(c, "仅统计本机发送，不含远端响应。").FontSize(10).TextColor(colTxt2).SingleLine()
						}
					})
				})
			})
		})
	})
	if panel.Valid() && panel.Dismissed() {
		s.dismissed = true
	}
}

func signalNumber(c *ui.Context, label, value string) {
	ui.Column(c).Width(0).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(2).Children(func() {
		ui.Text(c, sessDash(value)).FontSize(12).Bold().TextColor(colTxt).SingleLine()
		ui.Text(c, label).FontSize(10).TextColor(colTxt2).SingleLine()
	})
}

// Use decimal bytes so that 8 Mbps corresponds to 1 MB/s. Count only
// validated video datagrams, not all traffic generated by the application.
func videoSize(n float64) string {
	units := [...]string{"B", "kB", "MB", "GB", "TB", "PB", "EB"}
	if n < 999.5 {
		return fmt.Sprintf("%.0f B", n)
	}
	i := 0
	for n >= 999.5 && i+1 < len(units) {
		n /= 1000
		i++
	}
	if n < 10 {
		return fmt.Sprintf("%.2f %s", n, units[i])
	}
	return fmt.Sprintf("%.1f %s", n, units[i])
}

func (s SessionStats) videoTraffic() string {
	if s.VideoBytes == 0 {
		return ""
	}
	total := "共 " + videoSize(float64(s.VideoBytes))
	if s.Bitrate == "" {
		return total
	}
	return videoSize(s.VideoKbps*125) + "/s · " + total
}
