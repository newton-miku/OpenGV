package host

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"opengv/internal/proto"
)

func watchTestPipe(t *testing.T) (net.Conn, net.Conn) {
	t.Helper()
	viewer, server := net.Pipe()
	t.Cleanup(func() { _ = viewer.Close(); _ = server.Close() })
	if err := viewer.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	return viewer, server
}

func readWatchTestType(t *testing.T, c net.Conn, want uint32) {
	t.Helper()
	if typ, err := proto.ReadType(c); err != nil || typ != want {
		t.Fatalf("read type = %d, %v; want %d", typ, err, want)
	}
}

func readWatchTestAuth(t *testing.T, c net.Conn, want uint32) {
	t.Helper()
	readWatchTestType(t, c, proto.CtrlAuthResult)
	b, err := proto.ReadN(c, 4)
	if err != nil {
		t.Fatal(err)
	}
	if got := binary.LittleEndian.Uint32(b); got != want {
		t.Fatalf("auth = %d; want %d", got, want)
	}
}

func TestWatchHandshakeRequiresPasswordAndLocalConsent(t *testing.T) {
	viewer, server := watchTestPipe(t)
	h := &Host{password: "fixture only", confirmAll: true}
	h.SetEnabled(true)
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.handle(server, proto.CtrlWatchHello)
	}()
	if _, err := viewer.Write(proto.U32(proto.ProtoVersion)); err != nil {
		t.Fatal(err)
	}
	readWatchTestType(t, viewer, proto.CtrlWatchReady)
	readWatchTestAuth(t, viewer, proto.AuthRequired)
	if err := proto.WriteMsg(viewer, proto.CtrlAuthReq, proto.Blob([]byte("wrong"))); err != nil {
		t.Fatal(err)
	}
	readWatchTestAuth(t, viewer, proto.AuthBad)
	if h.PendingConsent() != nil {
		t.Fatal("an incorrect password reached local consent")
	}
	if err := proto.WriteMsg(viewer, proto.CtrlAuthReq, proto.Blob([]byte(h.password))); err != nil {
		t.Fatal(err)
	}
	readWatchTestAuth(t, viewer, proto.AuthWait)
	r := h.PendingConsent()
	if r == nil || !strings.Contains(r.Peer(), "仅观看") || !r.Answer(false) {
		t.Fatalf("no local watch consent to deny: %v", r)
	}
	readWatchTestAuth(t, viewer, proto.AuthRejected)
	if typ, err := proto.ReadType(viewer); !errors.Is(err, io.EOF) {
		t.Fatalf("denial leaked a following message: %d, %v", typ, err)
	}
	<-done
	if h.PendingConsent() != nil || r.Answer(true) {
		t.Fatal("a denied request survived the connection")
	}
}

func TestWatchSessionAllowsOnlyPlaybackControl(t *testing.T) {
	viewer, server := watchTestPipe(t)
	s := &session{c: server, watchOnly: true, displaySwitchV1: true, dispCh: make(chan proto.DisplaySwitchRequest, 1)}
	go func() { defer server.Close(); s.controlLoop() }()
	req := proto.DisplaySwitchRequest{ID: 1, Index: 1}
	if err := proto.WriteMsg(viewer, proto.CtrlDisplaySwitch, req.Marshal()); err != nil {
		t.Fatal(err)
	}
	if err := proto.WriteMsg(viewer, proto.CtrlKeyframe, nil); err != nil {
		t.Fatal(err)
	}
	if err := proto.WriteMsg(viewer, proto.CtrlPing, nil); err != nil {
		t.Fatal(err)
	}
	readWatchTestType(t, viewer, proto.CtrlPong)
	if !s.requestIDR.Load() {
		t.Fatal("watcher's keyframe request was not accepted")
	}
	select {
	case got := <-s.dispCh:
		if got != req {
			t.Fatalf("display request = %+v; want %+v", got, req)
		}
	default:
		t.Fatal("watcher's display request was not accepted")
	}
}

func TestWatchRejectsOtherControlsBeforeReadingPayload(t *testing.T) {
	for _, tc := range []struct {
		name string
		typ  uint32
	}{
		{"mouse-mode", proto.CtrlSetMouseMode}, {"input", proto.CtrlInputEvent},
		{"clipboard-text", proto.CtrlClipText}, {"clipboard-image", proto.CtrlClipImage},
		{"display-mode", proto.CtrlDisplayMode}, {"legacy-display", proto.CtrlSelectDisplay},
		{"quality", proto.CtrlQuality}, {"privacy", proto.CtrlPrivacy}, {"stats", proto.CtrlStats},
		{"upgrade", proto.CtrlHello}, {"unknown", 0xffffffff},
	} {
		t.Run(tc.name, func(t *testing.T) {
			viewer, server := watchTestPipe(t)
			s := &session{c: server, watchOnly: true, displaySwitchV1: true}
			go func() { defer server.Close(); s.controlLoop() }()
			// Send only the header. A watch session should close rather than
			// read the payload or invoke any native input / clipboard operation.
			if err := proto.WriteMsg(viewer, tc.typ, nil); err != nil {
				t.Fatal(err)
			}
			if typ, err := proto.ReadType(viewer); !errors.Is(err, io.EOF) {
				t.Fatalf("watch accepted control %d: next = %d, %v", tc.typ, typ, err)
			}
		})
	}
}
