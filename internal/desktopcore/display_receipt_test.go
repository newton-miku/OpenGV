package desktopcore

import (
	"testing"

	"opengv/internal/proto"
)

func TestDisplayReceiptDecisions(t *testing.T) {
	req := proto.DisplaySwitchRequest{ID: 7, Index: 1}
	for _, tc := range []struct {
		name      string
		r         proto.DisplaySwitchResult
		duplicate bool
		ok, fail  bool
	}{
		{"applied", proto.DisplaySwitchResult{ID: 7, Index: 1, Width: 1280, Height: 720}, false, true, false},
		{"restored", proto.DisplaySwitchResult{ID: 7, Status: proto.DisplaySwitchRestored, Width: 640, Height: 480}, false, true, false},
		{"rejected", proto.DisplaySwitchResult{ID: 7, Status: proto.DisplaySwitchRejected}, false, true, false},
		{"wrong index", proto.DisplaySwitchResult{ID: 7, Index: 1, Status: proto.DisplaySwitchRestored}, false, false, true},
		{"invalid size", proto.DisplaySwitchResult{ID: 7, Index: 1, Width: 641, Height: 480}, false, false, true},
		{"unknown status", proto.DisplaySwitchResult{ID: 7, Status: 99}, false, false, true},
		{"stale", proto.DisplaySwitchResult{ID: 6, Status: 99}, false, false, false},
		{"duplicate", proto.DisplaySwitchResult{ID: 7, Status: 99}, true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ok, err := CheckDisplayReceipt(req, tc.duplicate, tc.r, 0, 2)
			if ok != tc.ok || (err != nil) != tc.fail {
				t.Fatalf("got (%t, %v)", ok, err)
			}
		})
	}
}

func TestFrameAtOrAfterSwitchWrap(t *testing.T) {
	const first = 65535
	for id, want := range map[uint16]bool{65534: false, 65535: true, 0: true, 32766: true, 32767: false} {
		if got := FrameAtOrAfter(id, first); got != want {
			t.Errorf("frame %d, first %d: got %t", id, first, got)
		}
	}
}
