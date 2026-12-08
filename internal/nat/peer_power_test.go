package nat

import (
	"testing"

	"opengv/internal/proto"
)

// Power messages are exactly four bytes and travel in one direction only; a
// controller must never accept one back from the host.
func TestDesktopPowerMessagesAreDirectional(t *testing.T) {
	four := make([]byte, 4)
	tests := []struct {
		name           string
		fromController bool
		typ            uint32
		body           []byte
		want           bool
	}{
		{name: "controller asks", fromController: true, typ: proto.CtrlPowerAction, body: four, want: true},
		{name: "controller truncated", fromController: true, typ: proto.CtrlPowerAction, body: make([]byte, 3), want: false},
		{name: "controller receives result", fromController: true, typ: proto.CtrlPowerResult, body: four, want: false},
		{name: "host answers", fromController: false, typ: proto.CtrlPowerResult, body: four, want: true},
		{name: "host truncated answer", fromController: false, typ: proto.CtrlPowerResult, body: make([]byte, 8), want: false},
		{name: "host sends request", fromController: false, typ: proto.CtrlPowerAction, body: four, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := validDesktopMessage(tt.fromController, tt.typ, tt.body); got != tt.want {
				t.Fatalf("validDesktopMessage(%v, %d) = %v, want %v", tt.fromController, tt.typ, got, tt.want)
			}
		})
	}
}
