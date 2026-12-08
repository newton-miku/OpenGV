package mobilelive

import (
	"encoding/binary"
	"testing"
	"time"

	"opengv/internal/proto"
)

// peerAnnounce builds one CtrlPeerInfo payload. The 4-byte length prefix is part of
// the wire format, not part of the JSON body.
func peerAnnounce(body string) []byte {
	raw := []byte(body)
	out := make([]byte, 4+len(raw))
	binary.LittleEndian.PutUint32(out, uint32(len(raw)))
	copy(out[4:], raw)
	return out
}

func TestPeerAnnouncementCarriesQualityProfile(t *testing.T) {
	s, l := openScript(t, nil)
	done := startReader(t, s)
	l.host(proto.CtrlPeerInfo, peerAnnounce(`{"displaySwitchV1":true,"qualitySettingsV1":true,"maxQualityFps":120,"displayRefreshHz":144,"activeVideoKbps":8000,"activeVideoFps":60}`))
	waitFor(t, func() bool { return s.State().QualitySupported })
	st := s.State()
	if !st.SwitchSupported || st.PeerMaxFPS != 120 || st.PeerHz != 144 {
		t.Fatalf("capabilities = %+v", st)
	}
	// The announced profile describes the host; it is not a receipt for a request.
	if st.AppliedKbps != 8000 || st.AppliedFPS != 60 || st.AppliedColor != 0 || st.QualityPending {
		t.Fatalf("announced profile = %+v", st)
	}
	if st.ReceivedW != 158 || st.ReceivedH != 92 {
		t.Fatalf("capture size = %+v", st)
	}
	joinReader(t, s, done)
}

func TestQualityRequestIsClampedAndSettledByItsOwnReceipt(t *testing.T) {
	s, l := openScript(t, nil)
	done := startReader(t, s)
	l.host(proto.CtrlPeerInfo, peerAnnounce(`{"qualitySettingsV1":true,"maxQualityFps":240,"displayRefreshHz":144}`))
	waitFor(t, func() bool { return s.State().QualitySupported })
	epoch := s.State().Epoch
	if !s.RequestQuality(epoch, 80000, 240, 0) {
		t.Fatal("an advertised host refused a valid profile")
	}
	req, err := proto.ParseQualitySettings(l.expect(t, proto.CtrlQualitySettings))
	if err != nil {
		t.Fatal(err)
	}
	// 240 fps on a 144 Hz host is clamped before it is sent, as on the desktop client.
	if req.Kbps != 80000 || req.FPS != 144 || req.Color != 0 || req.ID == 0 {
		t.Fatalf("request = %+v", req)
	}
	st := s.State()
	if !st.QualityPending || st.RequestedFPS != 144 || st.RequestedKbps != 80000 || st.AppliedKbps != 0 || st.AppliedFPS != 0 {
		t.Fatalf("pending state = %+v", st)
	}
	if s.RequestQuality(epoch, 8000, 60, 0) {
		t.Fatal("a second request was accepted while one was in flight")
	}
	l.host(proto.CtrlQualityApplied, proto.QualitySettings{ID: req.ID, Kbps: 12000, FPS: 144, Color: 0}.Marshal())
	waitFor(t, func() bool { return !s.State().QualityPending })
	st = s.State()
	if st.AppliedKbps != 12000 || st.AppliedFPS != 144 || st.RequestedKbps != 80000 {
		t.Fatalf("applied profile = %+v", st)
	}
	joinReader(t, s, done)
}

func TestRefusedBitrateKeepsThePreviousValue(t *testing.T) {
	s, l := openScript(t, nil)
	done := startReader(t, s)
	l.host(proto.CtrlPeerInfo, peerAnnounce(`{"qualitySettingsV1":true,"activeVideoKbps":8000,"activeVideoFps":60}`))
	waitFor(t, func() bool { return s.State().AppliedKbps == 8000 })
	epoch := s.State().Epoch
	if !s.RequestQuality(epoch, 30000, 60, 0) {
		t.Fatal("request refused")
	}
	req, err := proto.ParseQualitySettings(l.expect(t, proto.CtrlQualitySettings))
	if err != nil {
		t.Fatal(err)
	}
	// Kbps=0 means the encoder refused the bitrate while the cadence still applied.
	l.host(proto.CtrlQualityApplied, proto.QualitySettings{ID: req.ID, Kbps: 0, FPS: 30, Color: 0}.Marshal())
	waitFor(t, func() bool { return !s.State().QualityPending })
	st := s.State()
	if st.AppliedKbps != 8000 || st.AppliedFPS != 30 || st.RequestedKbps != 30000 {
		t.Fatalf("refusal overwrote the running profile: %+v", st)
	}
	joinReader(t, s, done)
}

func TestReceiptForAnotherRequestIsIgnored(t *testing.T) {
	s, l := openScript(t, nil)
	if !s.peerInfo(peerAnnounce(`{"qualitySettingsV1":true,"activeVideoKbps":8000,"activeVideoFps":60}`)) {
		t.Fatal("announcement not parsed")
	}
	if !s.RequestQuality(1, 30000, 60, 0) {
		t.Fatal("request refused")
	}
	req, err := proto.ParseQualitySettings(l.expect(t, proto.CtrlQualitySettings))
	if err != nil {
		t.Fatal(err)
	}
	s.qualityApplied(proto.QualitySettings{ID: req.ID + 1, Kbps: 1000, FPS: 15})
	if st := s.State(); !st.QualityPending || st.AppliedKbps != 8000 || st.AppliedFPS != 60 {
		t.Fatalf("a receipt for another request settled this one: %+v", st)
	}
}

func TestUnansweredQualityRequestExpiresWithoutInventingValues(t *testing.T) {
	s, _ := openScript(t, nil)
	if !s.peerInfo(peerAnnounce(`{"qualitySettingsV1":true}`)) {
		t.Fatal("announcement not parsed")
	}
	if !s.RequestQuality(1, 8000, 60, 0) {
		t.Fatal("request refused")
	}
	if err := s.check(time.Now().Add(qualityTimeout + time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	st := s.State()
	if st.QualityPending || st.AppliedKbps != 0 || st.AppliedFPS != 0 || st.RequestedKbps != 8000 {
		t.Fatalf("expired request = %+v", st)
	}

	if !s.RequestQuality(1, 8000, 60, 0) {
		t.Fatal("the expired request was never released for a retry")
	}
}

func TestQualityIsRefusedWithoutAdvertisedSupport(t *testing.T) {
	s, l := openScript(t, nil)
	if s.RequestQuality(1, 8000, 60, 0) {
		t.Fatal("a host that never advertised qualitySettingsV1 accepted a request")
	}
	select {
	case m := <-l.sent:
		t.Fatalf("unexpected write %d", m.Type)
	default:
	}
	if s.RequestQuality(1, 999, 60, 0) || s.RequestQuality(1, 8000, 241, 0) || s.RequestQuality(1, 8000, 60, 3) {
		t.Fatal("out-of-range profile accepted")
	}
}
