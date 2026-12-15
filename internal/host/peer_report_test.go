package host

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"testing"
	"testing/synctest"
	"time"

	"opengv/internal/ident"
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
		s.onlyAVC.Store(true)
		if !s.prepareAVCRestart() || !s.needsIDR || s.nvenc || s.nvencTried || s.lastEncoder != "" ||
			s.ratesReady || s.captureFPS10 != 0 || s.encodeFPS10 != 0 || *s.videoTiming != (videoTiming{}) {
			t.Fatalf("codec %d: previous encoder survived the AVC boundary", codec)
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
