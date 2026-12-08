package desktopcore

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"testing"

	"opengv/internal/proto"
)

type mediaStep struct {
	typ  uint32
	body []byte
}

// Host order and framing follow the v1 Windows receiver, including the
// four-byte length prefix even when the codec configuration is empty.
func mediaTranscript(displays []proto.DisplayDesc, selected uint32, server proto.ServerInfo, codec []byte) mediaScript {
	return mediaScript{
		{proto.CtrlHostInfo, proto.Blob([]byte("Account receiver"))},
		{proto.CtrlDisplayList, proto.DisplayList(displays)},
		{proto.CtrlSelectDisplay, proto.U32(selected)},
		{proto.CtrlServerInfo, server.Marshal()},
		{proto.CtrlVideoCodecData, proto.Blob(codec)},
	}
}

type mediaScript []mediaStep

func (s *mediaScript) ReadControl(context.Context) (uint32, []byte, error) {
	if len(*s) == 0 {
		return 0, nil, io.EOF
	}
	m := (*s)[0]
	*s = (*s)[1:]
	return m.typ, m.body, nil
}

func (s *mediaScript) WriteControl(_ context.Context, typ uint32, b []byte) error {
	if len(*s) == 0 || (*s)[0].typ != typ || !bytes.Equal((*s)[0].body, b) {
		return fmt.Errorf("unexpected controller message: type %d, body %x", typ, b)
	}
	*s = (*s)[1:]
	return nil
}

func TestNegotiateMediaHostTranscript(t *testing.T) {
	server := proto.ServerInfo{Width: 1280, Height: 720, FPS: 30, BitrateKbps: 4000}
	for _, primary := range []uint32{0, 1} {
		for _, config := range [][]byte{nil, {0, 0, 0, 1, 0x67, 0x42}} {
			displays := []proto.DisplayDesc{{ID: 42}, {ID: 99, Primary: primary}}
			script := mediaTranscript(displays, primary, server, config)
			wire := script[4].body
			got, err := NegotiateMedia(context.Background(), &script)
			if err != nil || len(script) != 0 {
				t.Fatalf("transcript: %v (%d steps remain)", err, len(script))
			}
			clear(wire)
			if got.DisplayIndex != int(primary) || len(got.Displays) != 2 || got.Displays[1] != displays[1] || got.Server != server || !bytes.Equal(got.CodecData, config) {
				t.Fatalf("incorrect setup or borrowed codec data: %+v", got)
			}
		}
	}
}

func TestNegotiateMediaRejectsInvalidTranscript(t *testing.T) {
	server := proto.ServerInfo{Width: 1280, Height: 720, FPS: 30}
	for _, tc := range []struct {
		name string
		step int
		msg  mediaStep
	}{
		{"wrong order", 0, mediaStep{proto.CtrlServerInfo, server.Marshal()}},
		{"host blob", 0, mediaStep{proto.CtrlHostInfo, proto.U32(1)}},
		{"empty list", 1, mediaStep{proto.CtrlDisplayList, proto.U32(0)}},
		{"excessive count", 1, mediaStep{proto.CtrlDisplayList, proto.U32(0xffffffff)}},
		{"bad selection", 2, mediaStep{proto.CtrlSelectDisplay, proto.U32(99)}},
		{"width", 3, mediaStep{proto.CtrlServerInfo, (proto.ServerInfo{Width: 1279, Height: 720, FPS: 30}).Marshal()}},
		{"fps", 3, mediaStep{proto.CtrlServerInfo, (proto.ServerInfo{Width: 1280, Height: 720, FPS: 481}).Marshal()}},
		{"other ports", 3, mediaStep{proto.CtrlServerInfo, (proto.ServerInfo{Width: 1280, Height: 720, FPS: 30, AudioPort: 1}).Marshal()}},
		{"codec prefix", 4, mediaStep{proto.CtrlVideoCodecData, proto.U32(9)}},
		{"codec length", 4, mediaStep{proto.CtrlVideoCodecData, proto.Blob(make([]byte, 8193))}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			script := mediaTranscript([]proto.DisplayDesc{{Primary: 1}}, 0, server, nil)
			script[tc.step] = tc.msg
			if _, err := NegotiateMedia(context.Background(), &script); err == nil {
				t.Fatal("invalid exchange succeeded")
			}
		})
	}
	for _, end := range []int{0, 1, 3, 4} {
		script := mediaTranscript([]proto.DisplayDesc{{}}, 0, server, nil)[:end]
		if _, err := NegotiateMedia(context.Background(), &script); err != io.EOF {
			t.Fatalf("missing step %d: got %v; want EOF", end, err)
		}
	}
}
