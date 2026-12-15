// Package streamhud formats a minimal, read-only overlay. It deliberately
// imports neither MyGo API: both renderers can use the same sample.
package streamhud

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

const (
	Width           = 96
	Font            = "Consolas, monospace"
	FontSize        = 12
	BackgroundAlpha = 0.43
	RowHeight       = 16
	Padding         = 4
	PreviewLabel    = "演示 · 非实测"
)

var dimensions = strings.NewReplacer("×", " ", "x", " ", "X", " ")

type Sample struct {
	Duration, Transport, FPS, Bitrate, RTT, Interval, Loss, Resolution string
	Preview                                                            bool
}

// Rows omits unavailable values; a measured zero is not missing.
func (s Sample) Rows() []string {
	rows := make([]string, 0, 9)
	for _, value := range [...]string{
		s.Duration, s.Transport, compactStatNumber(s.FPS, "fps"),
		compactStatBitrate(s.Bitrate), compactStatNumber(s.RTT, "ms"),
		compactStatNumber(s.Interval, "ms frm."), compactStatLoss(s.Loss),
		compactStatResolution(s.Resolution),
	} {
		if value != "" && value != "—" {
			rows = append(rows, value)
		}
	}
	if s.Preview {
		rows = append(rows, PreviewLabel)
	}
	return rows
}

func Duration(d time.Duration) string {
	s := int64(d / time.Second)
	return fmt.Sprintf("%02d:%02d:%02d", s/3600, s/60%60, s%60)
}

// Bitrate keeps the precision of the measured rate on near-idle desktops.
func Bitrate(kbps float64) string {
	if kbps < 1000 {
		return fmt.Sprintf("%.1f Kbps", kbps)
	}
	return fmt.Sprintf("%.1f Mbps", kbps/1000)
}

func compactStatNumber(value, unit string) string {
	fields := strings.Fields(strings.TrimSpace(value))
	if len(fields) == 0 {
		return "—"
	}
	n, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return strings.TrimSpace(value)
	}
	return fmt.Sprintf("%.0f %s", n, unit)
}

func compactStatBitrate(value string) string {
	fields := strings.Fields(strings.TrimSpace(value))
	if len(fields) == 0 {
		return "—"
	}
	n, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return strings.TrimSpace(value)
	}
	if strings.Contains(strings.ToLower(value), "mbps") {
		n *= 1000
	}
	return Bitrate(n)
}

func compactStatLoss(value string) string {
	fields := strings.Fields(strings.TrimSpace(value))
	if len(fields) == 0 {
		return "—"
	}
	n, err := strconv.ParseFloat(strings.TrimSuffix(fields[0], "%"), 64)
	if err != nil {
		return strings.TrimSpace(value)
	}
	return fmt.Sprintf("%.1f%% loss", n)
}

func compactStatResolution(value string) string {
	value = strings.TrimSpace(value)
	normalized := dimensions.Replace(value)
	var w, h int
	if _, err := fmt.Sscanf(normalized, "%d %d", &w, &h); err == nil && w > 0 && h > 0 {
		if h > w {
			w, h = h, w
		}
		switch {
		case w == 3840 && h == 2160 || w == 4096 && h == 2160:
			return "4K"
		case w == 2560 && h == 1440:
			return "2K"
		default:
			return fmt.Sprintf("%dp", h)
		}
	}
	switch strings.ToUpper(value) {
	case "2160P", "4K":
		return "4K"
	case "1440P", "2K":
		return "2K"
	}
	return strings.TrimSpace(value)
}
