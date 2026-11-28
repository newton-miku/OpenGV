package host

import (
	"testing"

	"opengv/internal/proto"
)

func TestValidDesktopInputAcceptsRemoteControls(t *testing.T) {
	for _, e := range []proto.InputEvent{
		{Type: proto.InMouseAbs, P1: 0, P2: 65535},
		{Type: proto.InMouseRel, P1: 12, P2: -34},
		{Type: proto.InMouseRel, P1: -32767, P2: 32767},
		{Type: proto.InMouseBtn, P1: 3, P2: 1},
		{Type: proto.InMouseWheel, P1: -120},
		{Type: proto.InKey, P1: 0xa2, P2: 0x1d, P3: 1},
	} {
		if !validDesktopInput(e) {
			t.Fatalf("valid input rejected: %+v", e)
		}
	}
}

func TestValidDesktopInputRejectsMalformedInput(t *testing.T) {
	for _, e := range []proto.InputEvent{
		{Type: proto.InMouseRel, P1: 32768},
		{Type: proto.InMouseRel, P1: -32768},
		{Type: proto.InMouseRel, P1: 0, P2: 0, P3: 1},
		{Type: proto.InMouseRel, P1: 0, P2: 0, P4: 1},
		{Type: proto.InMouseAbs, P1: 70000},
		{Type: proto.InMouseBtn, P1: 4, P2: 1},
		{Type: 99},
	} {
		if validDesktopInput(e) {
			t.Fatalf("malformed input accepted: %+v", e)
		}
	}
}
