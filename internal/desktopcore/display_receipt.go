package desktopcore

import (
	"fmt"

	"opengv/internal/proto"
)

// CheckDisplayReceipt ignores stale or duplicate results. Applied selects the
// requested display; Rejected and Restored refer to the previously active one.
func CheckDisplayReceipt(request proto.DisplaySwitchRequest, alreadyReceived bool, r proto.DisplaySwitchResult, active, count int) (bool, error) {
	if r.ID != request.ID || alreadyReceived {
		return false, nil // stale or duplicate reply
	}
	want := uint32(active)
	switch r.Status {
	case proto.DisplaySwitchApplied:
		want = request.Index
	case proto.DisplaySwitchRejected, proto.DisplaySwitchRestored:
	default:
		return false, fmt.Errorf("被控端返回了未知的切屏结果")
	}
	if r.Index != want || r.Index >= uint32(count) {
		return false, fmt.Errorf("切屏回执的显示屏与请求不一致")
	}
	if r.Status != proto.DisplaySwitchRejected && !proto.ValidNV12Dimensions(r.Width, r.Height) {
		return false, fmt.Errorf("切屏回执的视频尺寸无效")
	}
	return true, nil
}

// FrameAtOrAfter compares frame IDs within the half-cycle switch window.
func FrameAtOrAfter(id, first uint16) bool {
	return int16(id-first) >= 0
}
