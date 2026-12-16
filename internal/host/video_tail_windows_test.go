package host

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"testing"

	"opengv/internal/ident"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

func lanTailSession() *session {
	return &session{h: &Host{localAssistance: true}, limitedAssist: true, vidAddr: &net.UDPAddr{}}
}

func acceptTailPacket(b []byte, _ *net.UDPAddr) (int, error) { return len(b), nil }

func checkVideoTail(t *testing.T, s *session, want uint32) {
	t.Helper()
	// Supply a synthetic identity, including a value that must never be echoed.
	b, _, _ := s.marshalEncoderReport("fixture", ident.PeerInfo{VideoTailV1: 123})
	got := decodePeerReport(t, nat.DesktopMessage{Type: proto.CtrlPeerInfo, Payload: b})
	if got.VideoTailV1 != want || bytes.Contains(b, []byte(`"videoTailV1":`)) != (want != 0) {
		t.Fatalf("want tail %d (zero must be absent), got %s", want, b[4:])
	}
	// An older decoder must still see the original report without knowing the extension.
	var legacy struct {
		Encoder string `json:"encoder"`
	}
	if err := json.Unmarshal(b[4:], &legacy); err != nil || legacy.Encoder != "fixture" {
		t.Fatalf("legacy report: %+v, %v", legacy, err)
	}
}

func TestVideoTailWrapAndLegacyPeer(t *testing.T) {
	s := lanTailSession()
	s.frameID = 65534
	checkVideoTail(t, s, 0)
	nal := make([]byte, proto.VideoMTU+1)
	for _, want := range []uint32{65535, 65536, 1, 2} {
		previous := s.videoTailV1
		writes := 0
		ok := s.sendUDPFragments(nal, func(b []byte, addr *net.UDPAddr) (int, error) {
			hdr, valid := proto.ParseVideoFrag(b)
			if !valid || addr != s.vidAddr || uint32(hdr.FrameID)+1 != want || hdr.FragCount != 2 ||
				int(hdr.FragIdx) != writes || int(hdr.PayloadLen) != len(b)-10 || s.videoTailV1 != previous {
				t.Fatalf("unexpected fragment or premature tail: %+v, tail %d", hdr, s.videoTailV1)
			}
			writes++
			return len(b), nil
		})
		if !ok || writes != 2 {
			t.Fatalf("complete frame: ok=%t writes=%d", ok, writes)
		}
		checkVideoTail(t, s, want)
	}
}

func TestVideoTailUnsentAndPartialWrites(t *testing.T) {
	s := lanTailSession()
	if s.sendUDPFragments(nil, acceptTailPacket) || s.sendFragments([]byte{1}) {
		t.Fatal("empty frame or missing socket counted as written")
	}
	s.vidAddr = nil
	if s.sendUDPFragments([]byte{1}, acceptTailPacket) {
		t.Fatal("unregistered media counted as written")
	}
	s.vidAddr = &net.UDPAddr{}
	checkVideoTail(t, s, 0)

	nal := make([]byte, 2*proto.VideoMTU+1)
	for _, failAt := range []int{1, 2, 3} {
		previous := s.videoTailV1
		writes := 0
		ok := s.sendUDPFragments(nal, func(b []byte, _ *net.UDPAddr) (int, error) {
			writes++
			if writes != failAt {
				return len(b), nil
			}
			if failAt == 2 {
				return len(b) - 1, nil // short datagram without an error
			}
			return len(b), io.ErrClosedPipe
		})
		if ok || writes != failAt {
			t.Fatalf("failed fragment %d: ok=%t writes=%d", failAt, ok, writes)
		}
		checkVideoTail(t, s, previous)
		next := s.frameID
		if !s.sendUDPFragments([]byte{1}, acceptTailPacket) {
			t.Fatal("could not resume after a failed write")
		}
		checkVideoTail(t, s, uint32(next)+1)
	}
}

func TestVideoTailLANControlOnly(t *testing.T) {
	for name, exclude := range map[string]func(*session){
		"watch":      func(s *session) { s.watchOnly = true },
		"web":        func(s *session) { s.h.webInvite = true },
		"unadmitted": func(s *session) { s.limitedAssist = false },
		"non-LAN":    func(s *session) { s.h.localAssistance = false },
	} {
		t.Run(name, func(t *testing.T) {
			s := lanTailSession()
			exclude(s)
			if !s.sendUDPFragments([]byte{1}, acceptTailPacket) || s.videoTailV1 != 0 {
				t.Fatal("excluded stream tracked a tail or changed write behavior")
			}
			s.videoTailV1 = 7
			checkVideoTail(t, s, 0)
		})
	}
	s, link := remoteProfile(t)
	link.route = directPair // allow the fixture's current bitrate
	s.desktop.identity.VideoTailV1 = 42
	if !s.sendFragments([]byte{1}) || link.writes != 1 || s.videoTailV1 != 0 || len(link.messages) != 0 {
		t.Fatal("desktop transport tracked a tail or sent extra control traffic")
	}
	s.reportEncoder("fixture")
	if len(link.messages) != 1 || decodePeerReport(t, link.messages[0]).VideoTailV1 != 0 {
		t.Fatal("desktop report inherited a LAN tail")
	}
}

func TestVideoTailSourceBoundary(t *testing.T) {
	s := lanTailSession()
	writeKey := func() {
		t.Helper()
		id := s.frameID
		if !s.sendUDPFragments([]byte{1}, acceptTailPacket) {
			t.Fatal("write failed")
		}
		s.needsIDR = false // video loop accepts the completely written keyframe
		checkVideoTail(t, s, uint32(id)+1)
	}
	writeKey()
	for _, reset := range []func(){
		s.closePipeline, // display switch, restoration and capture loss all close first
		s.encoderBoundary,
		func() {
			s.nvenc, s.activeCodec = true, proto.HEVC
			s.onlyAVC.Store(true)
			if !s.prepareAVCRestart() {
				t.Fatal("AVC restart did not run")
			}
		},
	} {
		next := s.frameID
		reset()
		if s.frameID != next {
			t.Fatal("source change reset the wire sequence")
		}
		checkVideoTail(t, s, 0)
		if s.sendUDPFragments([]byte{1}, func([]byte, *net.UDPAddr) (int, error) { return 0, io.ErrShortWrite }) {
			t.Fatal("failed new keyframe counted as written")
		}
		checkVideoTail(t, s, 0)
		writeKey()
	}
}
