package desktopcore

import "opengv/internal/proto"

// FrameRateTiers lists the selectable cadences in ascending order. Zero
// ("follow host") is a session-only option, not a saved or automatic tier.
func FrameRateTiers() []int32 {
	return []int32{30, 60, 90, 120, 144, 165, 240}
}

// LegacyQualityFPS is a hard wire limit: older hosts close the session if
// they receive a higher frame rate.
const LegacyQualityFPS = 144

func PeerFPSLimit(declared int32) int32 {
	if declared <= 0 {
		return LegacyQualityFPS
	}
	return min(declared, proto.MaxQualityFPS)
}

// ClampQualityFPS never rounds a protocol or encoder limit up. Only a
// display mode can be a rounded measurement (e.g. 59.94 reported as 59 Hz).
// Callers reject invalid results, e.g. a panel below the protocol minimum.
func ClampQualityFPS(fps, declared int32, displayHz uint32) int32 {
	fps = min(fps, PeerFPSLimit(declared))
	if fps > 0 && displayHz > 0 && int64(fps) > int64(displayHz)+2 {
		return int32(displayHz)
	}
	return fps
}
