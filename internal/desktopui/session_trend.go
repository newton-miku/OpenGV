package desktopui

import (
	"strings"

	"github.com/egoist/mygo/style"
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
func (s *Session) signalTrend(compact bool) {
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

	ui.Row().Style(style.Width(style.Fill), style.Height(14), style.NoShrink(true), style.Align(style.Center), style.Gap(8)).Children(func() {
		ui.Text("延迟趋势 · 近 30 秒").Style(style.FontSize(10), style.TextColor(colTxt2), style.SingleLine(true))
		ui.Spacer()
		if count < len(trend.Samples) {
			ui.Textf("%d 次采样", count).Style(style.FontSize(10), style.TextColor(colTxt2), style.SingleLine(true))
		}
		ui.Textf("峰值 %d ms", peak).Style(style.FontSize(10), style.TextColor(colTxt), style.SingleLine(true))
	})

	// A 50 ms minimum scale avoids magnifying tiny fluctuations. Reserve a
	// visible tick for zero; only unmeasured slots are completely blank.
	height, padY, gap := float32(22), float32(3), float32(6)
	if compact {
		// Keep the first connection detail visible in a 240 DIP window.
		height, padY, gap = 12, 1, 2
	}
	scale := float32(max(50, peak))
	ui.Row().Style(style.Width(style.Fill), style.Height(height+2*padY), style.NoShrink(true), style.Align(style.End), style.Gap(3), style.Padding(padY, 4), style.Radius(4), style.Background(colField)).Role(ui.RoleImage).Label("往返延迟趋势图").
		Description("每秒一格，右侧最新，空白表示无数据。").Children(func() {
		for i, ms := range trend.Samples {
			bar := ui.Box().Style(style.Width(0), style.Grow(1), style.MinWidth(0))
			if trend.Valid&(1<<i) != 0 {
				bar.Style(style.Height(2+(height-2)*float32(ms)/scale), style.Radius(2), style.Background(colBlueD))
			}
		}
	})
	ui.Box().Style(style.Height(gap), style.NoShrink(true))
}
