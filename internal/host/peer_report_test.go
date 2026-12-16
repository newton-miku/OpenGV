package host

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"testing"
	"testing/synctest"
	"time"

	"opengv/internal/ident"
	"opengv/internal/media"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

func decodePeerReport(t *testing.T, m nat.DesktopMessage) ident.PeerInfo {
	t.Helper()
	b := m.Payload
	if m.Type != proto.CtrlPeerInfo || len(b) < 4 || int(binary.LittleEndian.Uint32(b)) != len(b)-4 {
		t.Fatal("invalid peer info framing")
	}
	var pi ident.PeerInfo
	if err := json.Unmarshal(b[4:], &pi); err != nil {
		t.Fatal(err)
	}
	return pi
}

func checkPeerReportSwitch(t *testing.T, m nat.DesktopMessage, id, display, hz uint32) ident.PeerInfo {
	t.Helper()
	pi := decodePeerReport(t, m)
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(m.Payload[4:], &fields); err != nil {
		t.Fatal(err)
	}
	_, hasID := fields["displaySwitchId"]
	_, hasDisplay := fields["captureDisplay"]
	if hasID != (id != 0) || hasDisplay != (display != 0) ||
		pi.DisplaySwitchID != id || pi.CaptureDisplay != display || pi.DisplayRefreshHz != hz {
		t.Fatalf("want switch %d, slot %d, refresh %d; got %s", id, display, hz, m.Payload[4:])
	}
	return pi
}

func TestPeerReportDisplaySwitchBinding(t *testing.T) {
	s, l := remoteProfile(t)
	s.desktop.identity = ident.PeerInfo{DisplaySwitchID: 91, CaptureDisplay: 9, DisplayRefreshHz: 75}
	s.displaySwitchV1, s.displayRefreshHz = true, 60
	s.capW, s.capH, s.frameID = 1920, 1080, 65535
	report := func(id, display uint32) ident.PeerInfo {
		t.Helper()
		s.reportEncoder("fixture")
		return checkPeerReportSwitch(t, l.messages[len(l.messages)-1], id, display, s.displayRefreshHz)
	}
	report(0, 0) // the handshake must not inherit an identity's switch
	s.dispIdx, s.displayRefreshHz = 2, 144
	for _, tc := range []struct{ id, status, wantID uint32 }{
		{0xffffffff, proto.DisplaySwitchApplied, 0xffffffff},
		{1, proto.DisplaySwitchRejected, 0xffffffff},
		{2, proto.DisplaySwitchRestored, 2},
	} {
		before := len(l.messages)
		if !s.replyDisplaySwitch(tc.id, tc.status) || len(l.messages) != before+1 {
			t.Fatal("expected exactly one switch reply")
		}
		m := l.messages[before]
		got, err := proto.ParseDisplaySwitchResult(m.Payload)
		want := proto.DisplaySwitchResult{ID: tc.id, Index: 2, Status: tc.status, Width: 1920, Height: 1080, FirstFrame: 65535}
		if m.Type != proto.CtrlDisplaySwitched || len(m.Payload) != 24 || err != nil || got != want {
			t.Fatalf("switch reply = %+v, %v; want %+v", got, err, want)
		}
		if pi := report(tc.wantID, 3); !pi.DisplaySwitchV1 || pi.RelativeDisplay != 0 {
			t.Fatalf("capture slot changed mouse hint: %+v", pi)
		}
	}
	s.smartMouse, s.mouseScene.relative = true, true
	if pi := report(2, 3); pi.RelativeDisplay != pi.CaptureDisplay {
		t.Fatal("display numbering differs from relative mouse numbering")
	}
	s.dispIdx, s.displayRefreshHz = 0, 120
	report(0, 0) // a new output cannot borrow the previous request ID
	if !s.replyDisplaySwitch(3, proto.DisplaySwitchApplied) {
		t.Fatal("switch back failed")
	}
	report(3, 1)
}

func TestPeerReportLegacyDisplaySwitch(t *testing.T) {
	for _, tc := range []struct {
		v1     bool
		status uint32
	}{
		{false, proto.DisplaySwitchApplied},
		{true, proto.DisplaySwitchApplied},
		{true, proto.DisplaySwitchRestored},
	} {
		s, l := remoteProfile(t)
		s.displaySwitchV1, s.capW, s.capH = tc.v1, 1920, 1080
		s.desktop.identity = ident.PeerInfo{DisplaySwitchV1: true, DisplaySwitchID: 7, CaptureDisplay: 4}
		// A nonzero ID alone does not establish a negotiated binding.
		if !s.replyDisplaySwitch(42, proto.DisplaySwitchApplied) {
			t.Fatal("fixture switch failed")
		}
		before := len(l.messages)
		if !s.switchDisplay(proto.DisplaySwitchRequest{}) || len(l.messages) != before {
			t.Fatal("legacy rejection must be silent")
		}
		s.reportEncoder("fixture")
		if tc.v1 {
			checkPeerReportSwitch(t, l.messages[before], 42, 1, 0)
		} else {
			checkPeerReportSwitch(t, l.messages[before], 0, 0, 0)
		}
		if !s.replyDisplaySwitch(0, tc.status) || len(l.messages) != before+2 {
			t.Fatal("expected one legacy reply")
		}
		m := l.messages[before+1]
		if m.Type != proto.CtrlDisplayModeOK || len(m.Payload) != 16 ||
			binary.LittleEndian.Uint32(m.Payload[4:]) != 1920 || binary.LittleEndian.Uint32(m.Payload[8:]) != 1080 {
			t.Fatalf("wrong legacy reply: %+v", m)
		}
		s.reportEncoder("fixture")
		checkPeerReportSwitch(t, l.messages[before+2], 0, 0, 0)
	}
}

func TestPeerReportPeriodicSnapshot(t *testing.T) {
	s, link := remoteProfile(t)
	s.reportEncoder("H.264 · Media Foundation")
	if len(link.messages) != 1 || decodePeerReport(t, link.messages[0]).VideoRatesV1 {
		t.Fatal("handshake must be synchronous and omit unsampled rates")
	}

	start := time.Unix(100, 0)
	s.videoTiming = new(videoTiming)
	s.pacing.start(false, false, false)
	s.updateVideoReport(start, 0, 0)
	s.lastEncoder = "H.264 · MF 硬件"
	s.reportEncoder(s.lastEncoder)
	s.mouseScene.sent = start
	for i := uint64(1); i <= 20; i++ {
		at := start.Add(time.Duration(i) * time.Millisecond)
		s.videoTiming.capture(i, at)
		s.videoTiming.written(i, at.Add(2*time.Millisecond), at.Add(3*time.Millisecond))
	}
	s.updateVideoReport(start.Add(time.Second), 30, 28)
	// Reuse video-worker state immediately, without waiting for the write.
	s.resetVideoRates()
	s.pacing.disable()
	s.lastEncoder = "H.264 · NVENC"
	s.publishProfile(videoProfile{60, 4500})
	s.rateWrites.Wait()
	if len(link.messages) != 3 || s.mouseScene.sent != start {
		t.Fatal("missing sample or asynchronous mouse renewal")
	}
	pi := decodePeerReport(t, link.messages[2])
	if pi.Encoder != "H.264 · MF 硬件" || pi.ActiveVideoFPS != 30 || !pi.VideoRatesV1 ||
		pi.CaptureFPS10 != 300 || pi.EncodeFPS10 != 280 || pi.VideoWriteP95US != 1000 || pi.CaptureWriteP95US != 3000 {
		t.Fatalf("wrong snapshot: %+v", pi)
	}
	s.updateVideoReport(start.Add(2*time.Second), 90, 88)
	if len(link.messages) != 4 || s.reportedProfile != s.activeProfile() {
		t.Fatal("profile change was not published synchronously")
	}
	pi = decodePeerReport(t, link.messages[3])
	if pi.Encoder != s.lastEncoder || pi.VideoRatesV1 || pi.VideoWriteP95US != 0 || pi.CaptureWriteP95US != 0 {
		t.Fatalf("old measurements after encoder change: %+v", pi)
	}
}

func TestPeerReportAVCRestart(t *testing.T) {
	for _, codec := range []byte{proto.AV1, proto.HEVC} {
		s, _ := remoteProfile(t)
		s.nvenc, s.nvencTried, s.activeCodec, s.lastEncoder = true, true, codec, "old"
		s.ratesReady, s.captureFPS10, s.encodeFPS10 = true, 600, 580
		s.videoTiming = &videoTiming{ratesAt: time.Now(), n: 20, writeP95: 1000}
		if s.prepareAVCRestart() || !s.ratesReady {
			t.Fatal("unrequested restart")
		}
		s.pacing, _ = primeStream(t)
		before := s.pacing.latest
		s.codecKey = true
		s.onlyAVC.Store(true)
		if !s.prepareAVCRestart() || !s.needsIDR || s.nvenc || s.nvencTried || s.lastEncoder != "" ||
			s.ratesReady || s.captureFPS10 != 0 || s.encodeFPS10 != 0 || *s.videoTiming != (videoTiming{}) {
			t.Fatalf("codec %d: previous encoder survived the AVC boundary", codec)
		}
		stale := s.pacing
		if s.codecKey || !s.pacing.enabled || s.pacing.verified || !s.pacing.pending ||
			s.pacing.latest == before || stale.written(before) || !s.pacing.written(s.pacing.latest) || s.pacing.pending {
			t.Fatal("AVC restart reused an old stream receipt or lost the new picture")
		}
		s.nvenc, s.activeCodec = true, 0 // H.264 opened, onlyAVC remains set
		now := time.Now()
		if s.sampleVideoRates(now, 600, 580) || s.prepareAVCRestart() ||
			!s.sampleVideoRates(now.Add(time.Second), 630, 609) || s.encodeFPS10 != 290 {
			t.Fatal("H.264 did not use an independent rate baseline")
		}
	}
}

// An unbuffered control stream stalls each write until the test reads it.
type stalledReportLink struct {
	*stubLink
	writes chan nat.DesktopMessage
}

func (l *stalledReportLink) WriteControl(_ context.Context, typ uint32, b []byte) error {
	select {
	case l.writes <- nat.DesktopMessage{Type: typ, Payload: b}:
		return nil
	case <-l.Done():
		return nat.ErrDesktopClosed
	}
}

func newStalledReportSession(t *testing.T) (*session, *stalledReportLink) {
	s, link := remoteProfile(t)
	l := &stalledReportLink{link.stubLink, make(chan nat.DesktopMessage)}
	s.desktop.peer = l
	s.videoTiming = new(videoTiming)
	s.lastEncoder, s.reportedProfile = "fixture", s.activeProfile()
	return s, l
}

func TestPeerReportDisplaySwitchWriteOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, l := newStalledReportSession(t)
		defer l.Close()
		s.displaySwitchV1, s.displayRefreshHz = true, 60
		start := time.Now()
		s.updateVideoReport(start, 0, 0)
		s.updateVideoReport(start.Add(time.Second), 30, 28) // pending old snapshot
		if err := s.openProfileEncoder(1920, 1080, func(int, int, int, int) (*media.Encoder, error) {
			return &media.Encoder{}, nil
		}); err != nil || s.lastEncoder != "" || !s.needsIDR {
			t.Fatalf("reopen must force a new first-frame report: %v", err)
		}
		s.dispIdx, s.displayRefreshHz = 1, 144
		done := make(chan bool, 1)
		go func() {
			ok := s.replyDisplaySwitch(8, proto.DisplaySwitchApplied)
			s.lastEncoder = "fixture" // same encoder name at the new IDR
			s.reportEncoder(s.lastEncoder)
			done <- ok
		}()
		checkPeerReportSwitch(t, <-l.writes, 0, 0, 60)
		if m := <-l.writes; m.Type != proto.CtrlDisplaySwitched {
			t.Fatalf("report overtook switch reply: %d", m.Type)
		}
		checkPeerReportSwitch(t, <-l.writes, 8, 2, 144)
		if !<-done {
			t.Fatal("switch failed")
		}
		s.updateVideoReport(start.Add(2*time.Second), 30, 28)
		s.updateVideoReport(start.Add(3*time.Second), 60, 58)
		checkPeerReportSwitch(t, <-l.writes, 8, 2, 144)
		s.rateWrites.Wait()
		l.Close()
		for _, id := range []uint32{9, 0} {
			if s.replyDisplaySwitch(id, proto.DisplaySwitchRestored) {
				t.Fatal("closed writer accepted a switch")
			}
			b, _, _ := s.encoderReport("fixture")
			checkPeerReportSwitch(t, nat.DesktopMessage{Type: proto.CtrlPeerInfo, Payload: b}, 8, 2, 144)
		}
	})
}

func TestPeerReportCongestionAndMouseOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, l := newStalledReportSession(t)
		defer l.Close()
		s.smartMouse, s.inputStopped = true, true // no native pointer observation
		start := time.Now()
		s.mouseScene = desktopMouseScene{relative: true, reported: 1, next: start.Add(5 * time.Second)}
		// No reader: the first sample is in flight, later samples must not queue.
		for i := uint64(0); i < 5; i++ {
			s.updateVideoReport(start.Add(time.Duration(i)*time.Second), i*30, i*25)
		}
		// Mouse release and a new sample coincide. The release must follow the
		// one pending snapshot, never be dropped or followed by a stale hint.
		done := make(chan struct{})
		go func() {
			s.updateVideoReport(start.Add(5*time.Second), 150, 120)
			close(done)
		}()
		first := decodePeerReport(t, <-l.writes)
		second := decodePeerReport(t, <-l.writes)
		<-done
		s.rateWrites.Wait()
		if first.RelativeDisplay != 1 || first.EncodeFPS10 != 250 ||
			second.RelativeDisplay != 0 || second.EncodeFPS10 != 200 || s.mouseScene.reported != 0 {
			t.Fatalf("out-of-order mouse reports: %+v then %+v", first, second)
		}
	})
}

func TestPeerReportBusyControlAndClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, l := newStalledReportSession(t)
		defer l.Close()
		start := time.Now()
		s.updateVideoReport(start, 0, 0)
		done := make(chan error, 1)
		go func() { done <- s.send(proto.CtrlPong, nil) }()
		synctest.Wait()
		s.updateVideoReport(start.Add(time.Second), 30, 28)
		if m := <-l.writes; m.Type != proto.CtrlPong || <-done != nil {
			t.Fatal("busy control write displaced")
		}
		s.rateWrites.Wait() // no sample waiting behind the control write
		s.updateVideoReport(start.Add(2*time.Second), 60, 57)
		synctest.Wait()
		if s.wmu.TryLock() {
			s.wmu.Unlock()
			t.Fatal("periodic reporting did not resume")
		}
		s.closeVideoTransport()
		if !s.wmu.TryLock() {
			t.Fatal("writer still reserved after shutdown")
		}
		s.wmu.Unlock()
	})
}
