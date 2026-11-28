package host

import (
	"net"
	"testing"
	"time"

	"opengv/internal/media"
	"opengv/internal/proto"
)

func TestDisplaySwitchRejectLeavesCurrentStream(t *testing.T) {
	for _, idx := range []uint32{0, 1, 99} {
		t.Run(map[uint32]string{0: "already-active", 1: "detached", 99: "out-of-range"}[idx], func(t *testing.T) {
			viewer, conn := net.Pipe()
			defer viewer.Close()
			defer conn.Close()
			if err := viewer.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
				t.Fatal(err)
			}
			s := &session{c: conn, dispIdx: 0, capW: 1920, capH: 1080, frameID: 65535,
				displays: []media.Display{{DeviceName: "current"}, {DeviceName: "OGV_NONEXISTENT_TEST_DEVICE"}}}
			ok := make(chan bool, 1)
			go func() { ok <- s.switchDisplay(proto.DisplaySwitchRequest{ID: 7, Index: idx}) }()
			typ, err := proto.ReadType(viewer)
			if err != nil || typ != proto.CtrlDisplaySwitched {
				t.Fatalf("reply type = %d, %v", typ, err)
			}
			raw, err := proto.ReadN(viewer, proto.DisplaySwitchResultSize)
			if err != nil {
				t.Fatal(err)
			}
			got, err := proto.ParseDisplaySwitchResult(raw)
			want := proto.DisplaySwitchResult{ID: 7, Index: 0, Status: proto.DisplaySwitchRejected, Width: 1920, Height: 1080, FirstFrame: 65535}
			if err != nil || got != want || !<-ok {
				t.Fatalf("reply = %+v, %v; want %+v", got, err, want)
			}
			if s.dispIdx != 0 || s.frameID != 65535 || s.needsIDR || s.cap != nil || s.enc != nil {
				t.Fatal("invalid target changed active capture state")
			}
			// Legacy clients do not expect a new reply for unsupported selections.
			s.c = nil
			if !s.switchDisplay(proto.DisplaySwitchRequest{Index: idx}) {
				t.Fatal("legacy invalid selection ended the session")
			}
		})
	}
}
