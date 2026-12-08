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
	{label: "120 fps", fps: 120},
	{label: "144 fps", fps: 144},
	{label: "240 fps", fps: 240},
}

// legacyQualityFPS is the ceiling a host that never advertised MaxQualityFPS
// still enforces: the original protocol rejected any cadence above 144.
const legacyQualityFPS = 144

// qualityHzSlack tolerates drivers that report 59/89/143 for 59.94/89.9/143.9 Hz,
// so a 60 FPS request on a 59 Hz mode is not presented as a downgrade.
const qualityHzSlack = 2

// fourKWidth and fourKHeight name the resolution class the 4K tiers assume.
const (
	fourKWidth  = 3840
	fourKHeight = 2160
)

// hostFPSLimit is the highest cadence this peer accepts: its advertised
// ceiling (144 when it never declared one) reduced by its selected display mode.
func (s *Session) hostFPSLimit() int32 {
	limit := s.HostMaxFPS
	if limit <= 0 {
		limit = legacyQualityFPS
	}
	if limit > proto.MaxQualityFPS {
		limit = proto.MaxQualityFPS
	}
	if hz := int32(s.HostDisplayHz); hz > 0 && hz < limit {
		return hz
	}
	return limit
}

// fpsSupported reports whether this peer can deliver a cadence. A tier above
// it stays visible but disabled, so a reduced ceiling is explained instead of
// silently requesting a cadence the host would throw away.
func (s *Session) fpsSupported(fps int32) bool {
	if fps <= 0 {
		return true
	}
	return fps <= s.hostFPSLimit()+qualityHzSlack
}

// modeSupported reports whether the peer can deliver a preset end to end: the
// 4K tiers also need a capture at least that large.
func (s *Session) modeSupported(mode sessionQualityMode) bool {
	if !s.fpsSupported(mode.fps) {
		return false
	}
	if mode.minWidth == 0 || mode.minHeight == 0 {
		return true
	}
	// An unreported capture size must not hide the tier: the host still clamps
	// the request and reports what it applied.
	if s.HostWidth <= 0 || s.HostHeight <= 0 {
		return true
	}
	return s.HostWidth >= int32(mode.minWidth) && s.HostHeight >= int32(mode.minHeight)
}

// qualityCeilingNote explains a reduced ceiling in the panel, so a disabled
// 4K240 chip reads as a host limit rather than a missing feature.
func (s *Session) qualityCeilingNote() string {
	var notes []string
	switch {
	case s.HostDisplayHz > 0 && !s.fpsSupported(proto.MaxQualityFPS):
		notes = append(notes, fmt.Sprintf("被控端显示器最高 %d Hz，高于该刷新率的帧率会按实际刷新率降级。", s.HostDisplayHz))
	case s.HostMaxFPS == 0 && s.HostDisplayHz == 0:
		notes = append(notes, fmt.Sprintf("被控端未声明高刷能力，最高按 %d fps 请求。", legacyQualityFPS))
	}
	if s.HostWidth > 0 && s.HostHeight > 0 && (s.HostWidth < fourKWidth || s.HostHeight < fourKHeight) {
		notes = append(notes, fmt.Sprintf("被控端当前采集 %d×%d，4K 档位不可用。", s.HostWidth, s.HostHeight))
	}
	return strings.Join(notes, " ")
}

// clampRequestFPS keeps a request inside what the peer accepts, so an older
// host never receives a cadence its parser rejects (that closes the session).
func (s *Session) clampRequestFPS(fps int32) int32 {
	if fps <= 0 {
		return fps
	}
	if limit := s.hostFPSLimit(); fps > limit+qualityHzSlack {
		return limit
	}
	return fps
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
		fps = s.clampRequestFPS(fps)
		if !proto.ValidQualityFPS(uint32(fps)) || !proto.ValidQualityColor(color) {
			return false
		}
		s.OnQualitySettings(kbps, fps, color)
	} else {
		s.OnQuality(kbps)
	}
	return true
}
