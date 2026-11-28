package nat

import (
	"opengv/internal/proto"
	"testing"
)

func TestDesktopQualityMessageDirections(t *testing.T) {
	good := (proto.QualityChange{ID: 1, Kbps: 14000}).Marshal()
	failed := (proto.QualityChange{ID: 1}).Marshal()
	for _, tc := range []struct {
		controller bool
		typ        uint32
		body       []byte
		want       bool
	}{
		{true, proto.CtrlQualityRequest, good, true},
		{false, proto.CtrlQualityRequest, good, false},
		{true, proto.CtrlQualityRequest, failed, false},
		{true, proto.CtrlQualityRequest, good[:7], false},
		{false, proto.CtrlQualityResult, good, true},
		{false, proto.CtrlQualityResult, failed, true},
		{true, proto.CtrlQualityResult, good, false},
		{false, proto.CtrlQualityResult, make([]byte, 8), false},
	} {
		if got := validDesktopMessage(tc.controller, tc.typ, tc.body); got != tc.want {
			t.Errorf("controller=%v type=%d len=%d got=%v want=%v", tc.controller, tc.typ, len(tc.body), got, tc.want)
		}
	}
}
