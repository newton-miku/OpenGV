package host

import (
	"context"
	"encoding/hex"
	"testing"
	"testing/synctest"

	"opengv/internal/desktopcore"
	"opengv/internal/mobilelive"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

// The in-process desktop link normally records whole AUs. mobilelive reads
// fragments; each synthetic SPS + PPS + slice header fits in one datagram.
type streamSizeLink struct{ *punchICE }

func (l streamSizeLink) WriteVideoFrame(ctx context.Context, id uint16, b []byte) error {
	h := proto.VideoFragHdr{FrameID: id, FragCount: 1, PayloadLen: uint16(len(b))}
	return l.punchICE.WriteVideoFrame(ctx, id, append(h.Marshal(), b...))
}

// Exercise the Android Go client, including actual negotiation, AVCGate,
// out-of-order switch and render receipts. No sockets, codec or real input.
func TestStreamSizeAndroidLoopback(t *testing.T) {
	for _, tc := range []struct {
		name        string
		tier        uint32
		first, next string
	}{
		// SPS 3: visible sizes after 4:2:0 crop, NOT macroblock padding.
		{"public-1080", 1080, "6742002825a01e0089f950", "6742002825a01e019fe210"}, // 1920x1080 -> 1920x802
		{"public-720", 720, "6742002825a014016e40", "6742002825a0140117e640"},     // 1280x720 -> 1280x534
		{"lan-native", 0, "6742003325a00f0010f9", "6742003325a00d702d64"},         // 3840x2160 -> 3440x1440
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, _ := remoteProfile(t)
				in, out := make(chan nat.DesktopMessage, 16), make(chan nat.DesktopMessage, 16)
				video := make(chan []byte, 8)
				phone := &punchICE{stubLink: newStubLink(), in: in, out: out, video: video}
				host := streamSizeLink{&punchICE{stubLink: newStubLink(), in: out, out: in, video: video}}
				defer host.Close()
				s.desktop.peer, s.desktop.relayMaxKbps = host, 0
				s.displaySwitchV1, s.streamTier, s.frameID = true, tc.tier, 65534
				displays := []proto.DisplayDesc{
					{Name: "UHD", Width: 3840, Height: 2160, Primary: 1},
					{Name: "Wide", Width: 3440, Height: 1440},
				}
				openTestStream(t, s, 3840, 2160)
				server := proto.ServerInfo{Width: uint32(s.capW), Height: uint32(s.capH), FPS: 30}
				var client *mobilelive.Session
				var err error
				if tc.tier == 0 {
					client, err = mobilelive.OpenWith(t.Context(), phone, desktopcore.MediaSetup{Displays: displays, Server: server})
				} else {
					for _, m := range []nat.DesktopMessage{
						{Type: proto.CtrlHostInfo, Payload: proto.Blob([]byte("test"))},
						{Type: proto.CtrlDisplayList, Payload: proto.DisplayList(displays)},
						{Type: proto.CtrlServerInfo, Payload: server.Marshal()},
						{Type: proto.CtrlVideoCodecData, Payload: proto.Blob(nil)},
					} {
						if err := s.send(m.Type, m.Payload); err != nil {
							t.Fatal(err)
						}
					}
					client, err = mobilelive.Open(t.Context(), phone)
				}
				if err != nil {
					t.Fatal(err)
				}
				done := make(chan error, 1)
				go func() { done <- client.Run(t.Context()) }()
				defer func() { client.Close(); <-done }()
				if st := client.State(); st.ReceivedW != s.capW || st.ReceivedH != s.capH {
					t.Fatalf("mobile used physical display instead of ServerInfo: %+v", st)
				}
				sendKey := func(sps string) {
					t.Helper()
					// PPS 4 references SPS 3, IDR slice references PPS 4.
					au, err := hex.DecodeString("00000001" + sps + "00000168290e3c8000000165b2c0")
					if err != nil || !proto.HasAnnexBIDR(au) || !s.sendFragments(au) {
						t.Fatal("failed to send test IDR")
					}
					synctest.Wait()
				}
				render := func(epoch int64) {
					t.Helper()
					f := client.NextFrame()
					if f == nil || !f.Key || f.Epoch != epoch || f.Width != s.capW || f.Height != s.capH ||
						!client.Submitted(f.Epoch, f.TimeUs) || !client.Rendered(f.Epoch, f.TimeUs) || client.State().ActiveDisplay != s.dispIdx {
						t.Fatalf("mobile rejected %dx%d epoch %d: %+v state=%+v", s.capW, s.capH, epoch, f, client.State())
					}
				}
				s.reportEncoder("H.264")
				sendKey(tc.first)
				render(1)

				for i, status := range []uint32{proto.DisplaySwitchApplied, proto.DisplaySwitchRestored} {
					if !client.SwitchDisplay(int64(i+1), 1-i) {
						t.Fatal("mobile switch refused")
					}
					var req proto.DisplaySwitchRequest
					for len(out) > 0 {
						m := <-out
						if m.Type == proto.CtrlStreamSize {
							t.Fatal("legacy controller requested a tier")
						}
						if m.Type == proto.CtrlDisplaySwitch {
							req, err = proto.ParseDisplaySwitchRequest(m.Payload)
							break
						}
					}
					if err != nil || req.ID == 0 || req.Index != uint32(1-i) || req.Tier != 0 {
						t.Fatalf("expected legacy 8-byte display request, got %+v, %v", req, err)
					}
					if i == 0 {
						sendKey(tc.first) // old ID 65535; new FirstFrame wraps to zero
						s.dispIdx = int(req.Index)
					}
					openTestStream(t, s, 3440, 1440)
					// Hold the control receipt while delivering the new video IDR.
					host.out = make(chan nat.DesktopMessage, 1)
					if !s.needsIDR || !s.replyDisplaySwitch(req.ID, status) {
						t.Fatal("missing switch boundary")
					}
					ack := <-host.out
					host.out = in
					sendKey(tc.next)
					if client.NextFrame() != nil {
						t.Fatal("early key escaped before receipt")
					}
					in <- ack
					s.reportEncoder("H.264")
					synctest.Wait()
					render(int64(i + 2))
				}
			})
		})
	}
}
