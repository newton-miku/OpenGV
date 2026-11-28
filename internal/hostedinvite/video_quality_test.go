package hostedinvite

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
	"opengv/internal/proto"
	"opengv/internal/webnative"
)

func TestVideoTierRespectsDeclaredReceiveLevel(t *testing.T) {
	for _, tc := range []struct {
		offer string
		want  proto.InviteVideoTier
		ok    bool
	}{
		{"4d001f", proto.Invite720p30, true}, // asymmetry alone is not a receive level
		{"4d0029", proto.Invite720p30, true}, // 4.1 cannot sustain 1080p60
		{"4d002a", proto.Invite1080p60, true},
		{"4d001f;max-recv-level=002a", proto.Invite1080p60, true},
		{"4d001f;max-recv-level=002a;max-fs=8192", proto.Invite1080p60, true},
		{"4d001f;max-recv-level=002a;max-fs=3600", proto.Invite720p30, true},
		{"4d001f;max-recv-level=002a;max-mbps=245760", proto.Invite720p30, true},
		{"4d001f;max-recv-level=002a;max-br=11999", proto.Invite720p30, true},
		{"4d001f;max-br=3999", 0, false},
		{"4d001f;max-recv-level=2a", 0, false},   // not profile-iop + level_idc
		{"4d001f;max-recv-level=802a", 0, false}, // cannot change subprofile
		{"4d001f;max-recv-level=001e", 0, false}, // weaker than default
		{"4d001f;max-recv-level=0090", 0, false},
		{"4d001e", 0, false},
	} {
		t.Run(tc.offer, func(t *testing.T) {
			raw := strings.Replace(chromeShape(), "4d001f", tc.offer, 1)
			v, err := offerTier(raw)
			if (err == nil) != tc.ok || tc.ok && v != tc.want {
				t.Fatalf("tier=%v err=%v, want %v admitted=%t", v, err, tc.want, tc.ok)
			}
		})
	}
	info := webnative.Info{Width: 1920, Height: 1080, FPS: 60, Kbps: 12000}
	base := chromeShape()
	if _, err := parseOffer(base, streamProfile{0x4d, 0x40, 42}, info); err != errMedia {
		t.Fatal("higher SPS sent to a default 3.1 receiver")
	}
	if _, err := parseOffer(base, streamProfile{0x4d, 0x40, 31}, info); err != errMedia {
		t.Fatal("source with lower reported SPS but excessive dimensions/MBPS admitted")
	}
	sym := strings.ReplaceAll(strings.Replace(base, "4d001f", "4d001f;max-recv-level=002a", 1), "level-asymmetry-allowed=1", "level-asymmetry-allowed=0")
	if v, err := offerTier(sym); err != nil || v != proto.Invite720p30 {
		t.Fatalf("symmetry-only compatibility fallback: tier=%v err=%v", v, err)
	}
}

func TestPionSendonlyAnswerMatchesActualMainSPSLevel(t *testing.T) {
	for _, tc := range []struct {
		name, recv, sent string
		sps              streamProfile
		info             webnative.Info
	}{
		{"1080p60", "4d001f;max-recv-level=002a", "4d002a", streamProfile{0x4d, 0x40, 42}, webnative.Info{Width: 1920, Height: 1080, FPS: 60, Kbps: 12000}},
		{"720p30", "4d001f", "4d001f", streamProfile{0x4d, 0x40, 31}, webnative.Info{Width: 1280, Height: 720, FPS: 30, Kbps: 4000}},
		{"portrait60", "4d001f;max-recv-level=002a", "4d0020", streamProfile{0x4d, 0x40, 32}, webnative.Info{Width: 606, Height: 1080, FPS: 60, Kbps: 12000}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine := new(webrtc.MediaEngine)
			receiverCodec := webrtc.RTPCodecParameters{PayloadType: 98, RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000, SDPFmtpLine: "packetization-mode=1;level-asymmetry-allowed=1;profile-level-id=" + tc.recv}}
			if err := engine.RegisterCodec(receiverCodec, webrtc.RTPCodecTypeVideo); err != nil {
				t.Fatal(err)
			}
			pc, err := webrtc.NewAPI(webrtc.WithSettingEngine(rtcSettings(true)), webrtc.WithMediaEngine(engine)).NewPeerConnection(webrtc.Configuration{BundlePolicy: webrtc.BundlePolicyMaxBundle, RTPHeaderEncryptionPolicy: webrtc.RTPHeaderEncryptionPolicyDisable})
			if err != nil {
				t.Fatal(err)
			}
			defer pc.GracefulClose()
			if _, err := pc.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
				t.Fatal(err)
			}
			if _, err := pc.CreateDataChannel("ogv-input-v1", nil); err != nil {
				t.Fatal(err)
			}
			gathered := webrtc.GatheringCompletePromise(pc)
			off, err := pc.CreateOffer(nil)
			if err != nil || pc.SetLocalDescription(off) != nil {
				t.Fatal("could not create fixture offer")
			}
			receiveWithin(t, gathered)
			// Pion models component 2 even with rtcp-mux. Our browser fixture uses
			// only its actual component 1 transport, just as Chromium does.
			lines := slices.DeleteFunc(strings.Split(pc.LocalDescription().SDP, "\r\n"), func(l string) bool {
				v, ok := strings.CutPrefix(l, "a=candidate:")
				return ok && len(strings.Fields(v)) >= 2 && strings.Fields(v)[1] == "2"
			})
			offer := strings.Join(lines, "\r\n")
			codec, err := parseOffer(offer, tc.sps, tc.info)
			if err != nil {
				t.Fatal(err)
			}
			ctx, expire := context.WithTimeout(context.Background(), 5*time.Second)
			defer expire()
			ctx, cancel := context.WithCancelCause(ctx)
			defer cancel(nil)
			m := newMemoryMedia()
			p, err := newPeer(ctx, cancel, m, &inputGate{ctx: ctx, send: m.Input}, codec, nil, true)
			if err != nil {
				t.Fatal(err)
			}
			defer p.close()
			ans, err := p.answer(ctx, offer, codec)
			if err != nil || !answerOK(ans, codec) || !strings.Contains(ans, "profile-level-id="+tc.sent) || strings.Contains(ans, "max-recv-level") {
				t.Fatalf("incorrect local sending level for real SPS %x: %v", tc.sps, err)
			}
			if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: ans}); err != nil {
				t.Fatal("fixture receiver did not accept generated answer")
			}
			t.Logf("SPS=%x answer=%s fitted=%dx%d@%d", tc.sps, tc.sent, tc.info.Width, tc.info.Height, tc.info.FPS)
		})
	}
}
