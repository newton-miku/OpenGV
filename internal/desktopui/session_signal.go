package desktopui

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/style"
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

func (s *Session) signalStatus() (string, style.Color, int) {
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
	warn, poor := style.RGB(0xB1, 0x62, 0x06), style.RGB(0xD2, 0x3B, 0x37)
	switch s.Stats.Network {
	case SignalLowDelay:
		return "低延迟", style.RGB(0x00, 0x82, 0x64), 3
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

func (s *Session) signalBars() {
	_, tone, lit := s.signalStatus()
	for i, height := range [...]float32{4, 7, 10} {
		ink := tone
		if lit > 0 && i >= lit {
			ink = style.RGBA(0x49, 0x50, 0x58, 0.24)
		}
		ui.Box().Style(style.Width(2), style.Height(height), style.Radius(1), style.Background(ink)).PassThrough(true)
	}
}

// Keep the three useful readings and the HUD switch one click away, even
// for a long display name or a detailed ICE route. Only details scroll.
func (s *Session) signalPanel(anchor ui.Element) {
	c := ui.Current()
	open := boolSignal(&s.open)
	anchor.Checked(open).Style(style.Checked(style.Background(colSessOn)))
	ui.PopoverBase(anchor, open, func(p ui.Element) {
		p.Style(style.Width(func() float32 { return min(312, max(1, c.Size().Get().Width-12)) }),
			style.Height(func() float32 { return min(380, max(1, c.Size().Get().Height-SessionTitleBarHeight-8)) }),
			style.Radius(10), style.Background(colWhite), style.BorderWidth(1), style.BorderColor(colLine),
			style.Shadow(style.BoxShadow{Y: 12, Blur: 30, Spread: -10, Color: colMenuShade}))
		ui.DynamicOn(func() bool { return c.Size().Get().Height < 350 }, func(compact bool) {
			pad, space, strip, toggle := float32(14), float32(9), float32(54), float32(40)
			if compact {
				pad, space, strip, toggle = 9, 4, 44, 32
			}
			ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(pad), style.Align(style.Stretch)).Children(func() {
				ui.Dynamic(func() {
					revision()
					stats := s.currentStats()
					label, tone, _ := s.signalStatus()
					ui.Row().Style(style.Width(style.Fill), style.Height(20), style.NoShrink(true), style.Align(style.Center), style.Gap(6)).Children(func() {
						ui.Text("连接信息").Style(style.FontSize(13), style.FontWeight(style.Bold), style.TextColor(colTxt), style.SingleLine(true))
						ui.Spacer()
						ui.Box().Style(style.Width(6), style.Height(6), style.Radius(3), style.Background(tone))
						ui.Text(label).Style(style.FontSize(11), style.TextColor(tone), style.SingleLine(true))
					})
					ui.Box().Style(style.Height(space), style.NoShrink(true))
					ui.Row().Style(style.Width(style.Fill), style.Height(strip), style.NoShrink(true), style.Align(style.Center), style.Radius(6), style.Background(colField)).Children(func() {
						signalNumber("往返延迟", stats.RTT)
						if stats.PresentFPS != "" {
							signalNumber("呈现帧率", stats.PresentFPS)
						} else {
							signalNumber("解码帧率", stats.FPS)
						}
						signalNumber("接收码率", stats.Bitrate)
					})
				})
				ui.Show(func() bool { revision(); return !s.Ended }, func() {
					ui.Row().Style(style.Width(style.Fill), style.Height(toggle), style.NoShrink(true), style.Align(style.Center)).Children(func() {
						ui.Text("显示网络状态").Style(style.FontSize(11), style.TextColor(colTxt), style.SingleLine(true))
						ui.Spacer()
						ui.DynamicOn(func() bool { revision(); return s.ShowStats }, func(visible bool) {
							switchControl("切换网络状态显示", visible, func() { s.setStatsVisible(!s.ShowStats) })
						})
					})
				})
				ui.Box().Style(style.Height(1), style.NoShrink(true), style.Background(colLine))
				ui.Box().Style(style.Height(8), style.NoShrink(true))
				ui.ScrollView().Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill)).Children(func() {
					ui.Column().Style(style.Width(style.Fill), style.Padding(0, 10, 0, 0)).Children(func() {
						ui.Dynamic(func() {
							revision()
							h := c.Size().Get().Height
							stats := s.currentStats()
							s.signalTrend(h < 270)
							traffic := stats.videoTraffic()
							if s.Preview || traffic == "" || h < 270 {
								sessSection("连接")
							} else {
								sessInfoRow("视频接收", traffic)
							}
							for _, f := range s.connectionFields() {
								sessInfoRow(f[0], f[1])
							}
							if !s.Preview && h < 270 && traffic != "" {
								sessInfoRow("视频接收", traffic)
							}
							ui.Box().Style(style.Height(10), style.NoShrink(true))
							section := "实时统计"
							if s.Ended {
								section = "统计已停止"
							} else if s.Preview {
								section = "演示统计"
							}
							sessSection(section)
							sessInfoRow("采集 / 编码", sessDash(stats.CaptureFPS)+" / "+sessDash(stats.EncodeFPS))
							sessInfoRow("接收帧率", stats.ReceiveFPS)
							sessInfoRow("解码帧率", stats.FPS)
							if stats.DecodeQueueP95 != "" {
								sessInfoRow("解码排队 P95", stats.DecodeQueueP95)
							}
							sessInfoRow("解码耗时", stats.DecodeMS)
							sessInfoRow("绘制帧率", stats.DrawFPS)
							sessInfoRow("DXGI 呈现帧率", stats.PresentFPS)
							if stats.PresentFPS != "" && !s.Preview {
								sessInfoRow("呈现间隔 P95", stats.PresentGapP95)
								sessInfoRow("最长呈现间隔", stats.PresentGapMax)
							}
							sessInfoRow("队列丢弃", stats.QueueDrops)
							sessInfoRow("画面提交帧率", stats.SubmitFPS)
							sessInfoRow("待提交帧替换", stats.CoalescedFPS)
							for _, f := range stats.qualityFields() {
								sessInfoRow(f[0], f[1])
							}
							ui.Text("提交指画面更新，呈现不代表屏幕刷新率。").Style(style.FontSize(10), style.TextColor(colTxt2), style.SingleLine(true))
							if !s.Preview && !s.Ended && stats.VideoWriteP95 != "" {
								ui.Box().Style(style.Height(10), style.NoShrink(true))
								sessSection("被控端视频 · 近 3 秒")
								if stats.CaptureWriteP95 != "" {
									sessInfoRow("采集后至写完 P95", stats.CaptureWriteP95)
								}
								sessInfoRow("分片发送 P95", stats.VideoWriteP95)
								ui.Text("含发送节奏等待，不含网络传输与显示。").Style(style.FontSize(10), style.TextColor(colTxt2), style.SingleLine(true))
							}
							if !s.ViewOnly && !s.Preview && !s.Ended && s.panelInputWait != "" && s.panelInputWrite != "" {
								ui.Box().Style(style.Height(10), style.NoShrink(true))
								sessSection("本机输入 · 打开前的 3 秒采样")
								sessInfoRow("输入排队 P95", s.panelInputWait)
								sessInfoRow("输入写出 P95", s.panelInputWrite)
								ui.Text("仅统计本机发送，不含远端响应。").Style(style.FontSize(10), style.TextColor(colTxt2), style.SingleLine(true))
							}
						})
					})
				})
			})
		})
	})
}

func signalNumber(label, value string) {
	ui.Column().Style(style.Width(0), style.Grow(1), style.MinWidth(0), style.Align(style.Center), style.Gap(2)).Children(func() {
		ui.Text(sessDash(value)).Style(style.FontSize(12), style.FontWeight(style.Bold), style.TextColor(colTxt), style.SingleLine(true))
		ui.Text(label).Style(style.FontSize(10), style.TextColor(colTxt2), style.SingleLine(true))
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
