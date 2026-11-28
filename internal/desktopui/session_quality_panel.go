package desktopui

import (
	"fmt"
	"strconv"
	"strings"

	"opengv/internal/proto"
)

var sessionFrameRates = []struct {
	label string
	fps   int32
}{
	{label: "跟随被控端", fps: 0},
	{label: "30 fps", fps: 30},
	{label: "60 fps", fps: 60},
	{label: "90 fps", fps: 90},
	{label: "144 fps", fps: 144},
}

var sessionColors = []struct {
	label  string
	detail string
	color  uint32
}{
	{label: "常规色彩", detail: "8 位 4:2:0", color: 0},
	{label: "真彩", detail: "4:4:4", color: 1},
	{label: "HDR", detail: "10 位", color: 2},
}

// Parse decimal Mbps at protocol precision (1 kbps), without rounding an
// out-of-range value into range or accepting Go literals, NaN or exponents.
func sessionQualityKbps(text string) (int32, bool) {
	whole, frac, point := strings.Cut(strings.TrimSpace(text), ".")
	if whole == "" || len(frac) > 3 || (point && frac == "") {
		return 0, false
	}
	var mbps, tail int32
	for i := 0; i < len(whole); i++ {
		if whole[i] < '0' || whole[i] > '9' {
			return 0, false
		}
		mbps = mbps*10 + int32(whole[i]-'0')
		if mbps > proto.MaxQualityKbps/1000 {
			return 0, false
		}
	}
	for i := 0; i < len(frac); i++ {
		if frac[i] < '0' || frac[i] > '9' {
			return 0, false
		}
		tail = tail*10 + int32(frac[i]-'0')
	}
	for i := len(frac); i < 3; i++ {
		tail *= 10
	}
	kbps := mbps*1000 + tail
	if !proto.ValidQualityKbps(uint32(kbps)) {
		return 0, false
	}
	return kbps, true
}

func sessionMbpsText(kbps int32) string {
	if kbps <= 0 {
		return ""
	}
	if kbps%1000 == 0 {
		return strconv.Itoa(int(kbps / 1000))
	}
	return strings.TrimRight(fmt.Sprintf("%d.%03d", kbps/1000, kbps%1000), "0")
}

func (s *Session) hasExtendedQuality() bool {
	return s.QualityControl && s.QualitySettings && s.OnQualitySettings != nil
}

func (s *Session) canEditQuality() bool {
	return !s.ViewOnly && !s.Ended && !s.QualityBusy && s.QualityControl && (s.OnQuality != nil || s.hasExtendedQuality())
}

// Preserve the requested pair when the encoder clamps it (including by relay policy).
// Confirmed targets and measurements must never become an implicit new request.
func (s *Session) qualityRequestBase() (int32, int32) {
	if s.QualityDesiredKbps > 0 {
		return s.QualityDesiredKbps, s.QualityDesiredFPS
	}
	return s.QualityKbps, s.QualityFPS
}

// Check permissions/capabilities again at dispatch time: a queued click may
// outlive the control session. V1 sends no FPS/color fields.
func (s *Session) requestPicture(kbps, fps int32, color uint32) bool {
	if !s.canEditQuality() || !proto.ValidQualityKbps(uint32(kbps)) {
		return false
	}
	if s.hasExtendedQuality() {
		if !proto.ValidQualityFPS(uint32(fps)) || !proto.ValidQualityColor(color) {
			return false
		}
		s.OnQualitySettings(kbps, fps, color)
	} else {
		s.OnQuality(kbps)
	}
	return true
}
