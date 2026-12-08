package mobilelive

import (
	"context"
	"strings"
	"testing"
	"time"

	"opengv/internal/desktopcore"
	"opengv/internal/proto"
)

// OpenWith must accept a setup the LAN handshake already negotiated, without
// reading a single control message: the message preloaded below would be that
// handshake's first read if OpenWith negotiated again.
func TestOpenWithSkipsNegotiation(t *testing.T) {
	link := newScript()
	defer link.Close()
	link.host(proto.CtrlHostInfo, proto.Blob([]byte("不会被读取")))
	setup := desktopcore.MediaSetup{
		Displays:     []proto.DisplayDesc{{ID: 1, Width: 1920, Height: 1080, Primary: 1, Name: "主屏"}},
		DisplayIndex: 0,
		Server:       proto.ServerInfo{Width: 1920, Height: 1080, FPS: 60},
		CodecData:    []byte{0, 0, 0, 1, 0x67},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s, err := OpenWith(ctx, link, setup)
	if err != nil {
		t.Fatalf("OpenWith: %v", err)
	}
	defer s.Close()
	state := s.State()
	if len(state.Displays) != 1 || !strings.Contains(state.Displays[0], "主屏") {
		t.Fatalf("displays = %v", state.Displays)
	}
	if state.ActiveDisplay != 0 || state.ReceivedW != 1920 || state.ReceivedH != 1080 {
		t.Fatalf("state = %+v", state)
	}
	if queued := len(link.control); queued != 1 {
		t.Fatalf("control queue = %d messages; OpenWith consumed the negotiation message", queued)
	}
}

func TestOpenWithValidatesSetup(t *testing.T) {
	link := newScript()
	defer link.Close()
	setup := desktopcore.MediaSetup{
		Displays:     []proto.DisplayDesc{{ID: 1, Width: 1920, Height: 1080, Primary: 1}},
		DisplayIndex: 4,
		Server:       proto.ServerInfo{Width: 1920, Height: 1080, FPS: 60},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := OpenWith(ctx, link, setup); err == nil {
		t.Fatal("an out-of-range display index was accepted")
	}
	link.Close()
}

func TestOpenWithReportsCancelledContext(t *testing.T) {
	link := newScript()
	defer link.Close()
	setup := desktopcore.MediaSetup{
		Displays: []proto.DisplayDesc{{ID: 1, Width: 1920, Height: 1080, Primary: 1}},
		Server:   proto.ServerInfo{Width: 1920, Height: 1080, FPS: 60},
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := OpenWith(ctx, link, setup); err == nil {
		t.Fatal("a cancelled admission context was accepted")
	}
}
