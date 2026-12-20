package host

import (
	"testing"
	"time"

	"opengv/internal/ident"
	"opengv/internal/media"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

func TestPublicVideoOfferAndFallback(t *testing.T) {
	s, _ := remoteProfile(t)
	b, _, _ := s.marshalEncoderReport("fixture", ident.PeerInfo{})
	offer := decodePeerReport(t, nat.DesktopMessage{Type: proto.CtrlPeerInfo, Payload: b})
	if !offer.PublicVideoV1 || offer.VideoRepairV1 || offer.VideoTailV1 != 0 {
		t.Fatalf("wrong initial public offer: %+v", offer)
	}
	s.nvenc, s.nvencTried, s.idrSeen = true, true, true
	fr := media.Frame{NV12: true}
	s.acceptPublicVideo(proto.Blob([]byte(`{"gameLayoutV1":true}`)))
	s.requestPublicAVC()
	if s.publicTailEnabled() || s.preparePublicCodec(fr) || s.onlyAVC.Load() || s.requestIDR.Load() {
		t.Fatal("legacy connection changed")
	}
	s.acceptPublicVideo(proto.PublicVideoReply(proto.HEVC))
	s.acceptPublicVideo(proto.PublicVideoReply(proto.AV1))
	s.videoTailV1 = 12
	if s.preparePublicCodec(media.Frame{}) || s.codecMask != 0 || !s.nvenc {
		t.Fatal("restart without a usable texture")
	}
	if !s.preparePublicCodec(fr) || s.codecMask != proto.HEVC || s.nvenc || s.nvencTried || !s.needsIDR || s.idrSeen || s.videoTailV1 != 0 {
		t.Fatal("not a clean, single codec boundary")
	}
	s.nvenc, s.nvencTried, s.activeCodec, s.needsIDR = true, true, proto.HEVC, false
	if s.preparePublicCodec(fr) {
		t.Fatal("offer consumed twice")
	}
	s.requestPublicAVC()
	if !s.onlyAVC.Load() || !s.requestIDR.take(&s.pacing) || !s.prepareAVCRestartForFrame(fr) || !s.needsIDR {
		t.Fatal("public AVC downgrade not latched at IDR")
	}
	s.requestPublicAVC()
	if s.requestIDR.Load() || s.preparePublicCodec(fr) {
		t.Fatal("repeated downgrade caused another restart")
	}
}

func TestPublicVideoAdmissionAndEarlyOffer(t *testing.T) {
	for _, mode := range []string{"LAN", "watch", "web", "no peer", "early", "MF", "tail only"} {
		t.Run(mode, func(t *testing.T) {
			s, _ := remoteProfile(t)
			mask := proto.AV1 | proto.HEVC
			switch mode {
			case "LAN":
				s.desktop = nil
			case "watch":
				s.watchOnly = true
			case "web":
				s.h.webInvite = true
			case "no peer":
				s.desktop.peer = nil
			case "MF":
				s.nvencTried = true
			case "tail only":
				mask = 0
			}
			s.acceptPublicVideo(proto.PublicVideoReply(mask))
			if s.preparePublicCodec(media.Frame{NV12: true}) {
				t.Fatal("restarted an inactive encoder")
			}
			want := mode == "early" || mode == "MF" || mode == "tail only"
			if s.publicTailEnabled() != want || want && s.codecMask != mask || !want && s.codecMask != 0 ||
				s.nvencTried != (mode == "MF") {
				t.Fatal("changed unsupported connection or disturbed MF")
			}
			if mask == 0 {
				s.requestPublicAVC()
				if s.onlyAVC.Load() || s.requestIDR.Load() {
					t.Fatal("an AVC-only viewer cannot restart the encoder")
				}
			}
		})
	}
}

func TestPublicVideoTailAndPeriodicKey(t *testing.T) {
	s, _ := remoteProfile(t)
	link := &pacedTestLink{stubLink: newStubLink()}
	s.desktop.peer, s.desktop.relayMaxKbps = link, 0
	s.frameID = 65534
	if !s.sendFragments([]byte{1}) {
		t.Fatal("legacy write")
	}
	checkVideoTail(t, s, 0)
	s.acceptPublicVideo(proto.PublicVideoReply(0))
	if !s.sendFragments([]byte{2}) {
		t.Fatal("public write")
	}
	checkVideoTail(t, s, 65536)
	link.err = nat.ErrDesktopBackpressure
	if s.sendFragments([]byte{3}) {
		t.Fatal("backpressure counted as success")
	}
	checkVideoTail(t, s, 65536)
	link.err = nil
	if !s.sendFragments([]byte{4}) {
		t.Fatal("second write")
	}
	checkVideoTail(t, s, 2)
	if s.allowVideoTail() || s.repair != nil {
		t.Fatal("WAN unexpectedly enabled LAN fragment repair")
	}
	now := time.Unix(100, 0)
	s.nvenc = true
	s.pacing = streamPacing{enabled: true, verified: true, repeatSince: now.Add(-time.Second), repeatAt: now}
	same, last := frameDamage{identical: true}, now.Add(-periodicKey)
	if s.periodicKeyDue(now, last, same, false) || !s.periodicKeyDue(now, last, same, true) ||
		!s.periodicKeyDue(now, last, frameDamage{}, false) || !s.periodicKeyDue(now, now.Add(-repaintKeyMax), same, false) {
		t.Fatal("quiet hold must be bounded and yield to motion/input")
	}
	s.encoderBoundary()
	checkVideoTail(t, s, 0)
}
