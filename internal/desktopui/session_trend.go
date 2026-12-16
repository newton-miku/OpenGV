package desktopui

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
)

// RTTTrend is a snapshot of 30 one-second RTT slots in milliseconds, oldest
// first. Bit i of Valid marks Samples[i] as measured, including a real 0 ms.
type RTTTrend struct {
	Samples [30]uint16
	Valid   uint32
}

// Keep empty seconds in place, even at either end of the window. A missing
// measurement is neither a zero nor evidence of a path between two readings.
func (s *Session) signalTrend(c *ui.Context, compact bool) {
	transport := strings.TrimSpace(s.Conn.Transport)
	if s.Ended || s.Preview || transport == "" || transport == SessionTransportUnavailable {
		return
	}
	trend := s.Stats.RTTTrend
	var count int
	var peak uint16
	for i, ms := range trend.Samples {
		if trend.Valid&(1<<i) != 0 {
			count++
			peak = max(peak, ms)
		}
	}
	if count < 2 {
		return
	}

	ui.Row(c).FillWidth().Height(14).Shrink(0).AlignItems(ui.Center).Gap(8).Children(func() {
		ui.Text(c, "延迟趋势 · 近 30 秒").FontSize(10).TextColor(colTxt2).SingleLine()
		ui.Spacer(c)
		if count < len(trend.Samples) {
			ui.Text(c, fmt.Sprintf("%d 次采样", count)).FontSize(10).TextColor(colTxt2).SingleLine()
		}
		ui.Text(c, fmt.Sprintf("峰值 %d ms", peak)).FontSize(10).TextColor(colTxt).SingleLine()
	})

	// A 50 ms minimum scale avoids magnifying tiny fluctuations. Reserve a
	// visible tick for zero; only unmeasured slots are completely blank.
	height, padY, gap := float32(22), float32(3), float32(6)
	if compact {
		// Keep the first connection detail visible in a 240 DIP window.
		height, padY, gap = 12, 1, 2
	}
	scale := float32(max(50, peak))
	ui.Row(c).FillWidth().Height(height+2*padY).Shrink(0).AlignItems(ui.End).Gap(3).Padding(padY, 4).
		Radius(4).Background(colField).Role(ui.RoleImage).Label("往返延迟趋势图").
		Description("每秒一格，右侧最新，空白表示无数据。").Children(func() {
		for i, ms := range trend.Samples {
			bar := ui.Box(c).Width(0).Grow(1).MinWidth(0)
			if trend.Valid&(1<<i) != 0 {
				bar.Height(2 + (height-2)*float32(ms)/scale).Radius(2).Background(colBlueD)
			}
		}
	})
	ui.Box(c).Height(gap).Shrink(0)
}
