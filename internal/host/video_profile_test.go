package host

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"opengv/internal/ident"
	"opengv/internal/media"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

type profileLink struct {
	*stubLink
	route           nat.ProbeResult
	err             error
	writes, queries int
	messages        []nat.DesktopMessage
}

func (p *profileLink) Route() (nat.ProbeResult, error) {
	p.queries++
	return p.route, p.err
}

func (p *profileLink) WriteVideoFrame(context.Context, uint16, []byte) error {
	p.writes++
	return nil
}

func (p *profileLink) WriteControl(_ context.Context, typ uint32, b []byte) error {
	p.messages = append(p.messages, nat.DesktopMessage{Type: typ, Payload: slices.Clone(b)})
	return nil
}

var (
	turnPair   = nat.ProbeResult{Route: "relay", LocalCandidate: "host", RemoteCandidate: "relay"}
	directPair = nat.ProbeResult{Route: "direct", LocalCandidate: "srflx", RemoteCandidate: "prflx"}
	denied     = errors.New("fixture rejected encoder")
)

func remoteProfile(t *testing.T) (*session, *profileLink) {
	t.Helper()
	l := &profileLink{stubLink: newStubLink(), route: turnPair}
	s := &session{h: &Host{}, desktop: &desktopMediaLink{ctx: t.Context(), peer: l, relayMaxKbps: 5000}}
	s.publishProfile(videoProfile{30, 8000})
	s.h.maxBitrate.Store(8000)
	return s, l
}

func TestRelayProfileUsesLiveAdmittedPair(t *testing.T) {
	s, l := remoteProfile(t)
	for _, c := range []struct {
		route nat.ProbeResult
		err   error
		want  int32
	}{
		{turnPair, nil, 5000}, {directPair, denied, 5000}, {nat.ProbeResult{}, nil, 5000},
		{nat.ProbeResult{Route: "direct", LocalCandidate: "host", RemoteCandidate: "relay"}, nil, 5000},
		{nat.ProbeResult{Route: "direct", LocalCandidate: "host", RemoteCandidate: "future"}, nil, 5000},
		{nat.ProbeResult{Route: "direct", LocalCandidate: "host", RemoteCandidate: "host"}, nil, 0}, {directPair, nil, 0},
	} {
		l.route, l.err = c.route, c.err
		if got := s.relayLimit(); got != c.want {
			t.Fatalf("pair %+v / %v: cap %d != %d", c.route, c.err, got, c.want)
		}
		if got := s.profileForRoute(s.relayLimit()).kbps; got != boundedRate(8000, c.want) {
			t.Fatalf("initial encoder opens at %d", got)
		}
	}
	s.desktop.relayMaxKbps = 0
	l.route = turnPair
	q := l.queries
	if s.relayLimit() != 0 || l.queries != q || s.profileForRoute(0).kbps != 8000 {
		t.Fatal("legacy broker invented a cap or observed ICE needlessly")
	}
	s.desktop = nil
	if s.relayLimit() != 0 || s.profileForRoute(0).kbps != 8000 {
		t.Fatal("LAN was capped")
	}
	for _, c := range []uint32{1, 999, 200001, ^uint32(0)} {
		if err := ServeAccountDesktopWithOptions(t.Context(), nil, "", "", ServerDesktopOptions{RelayMaxKbps: c}); err == nil || errors.Is(err, nat.ErrDesktopNotAdmitted) {
			t.Fatalf("invalid cap %d not rejected before handshake: %v", c, err)
		}
	}
}

func TestRouteReselectionDropsOverCapAndKeepsRequest(t *testing.T) {
	s, l := remoteProfile(t)
	s.h.maxBitrate.Store(30000)
	s.publishProfile(videoProfile{144, 30000})
	var restart, increase []int32
	down := func(p videoProfile) bool { restart = append(restart, p.kbps); s.encoderBoundary(); return true }
	up := func(p videoProfile) bool { increase = append(increase, p.kbps); return true }
	s.requestedRate.Store(27000)
	if s.desktop.sendVideo(s, []byte{1}) || l.writes != 0 || s.frameID != 0 || !s.requestIDR.Load() {
		t.Fatal("old direct AU escaped into TURN")
	}
	if !s.refreshRoute(up, down) || !s.needsIDR || s.activeProfile() != (videoProfile{144, 5000}) || s.requestedRate.Load() != 0 || s.h.maxBitrate.Load() != 30000 {
		t.Fatal("failed to tighten at IDR with independent user ceiling")
	}
	if !s.desktop.sendVideo(s, []byte{1}) || l.writes != 1 {
		t.Fatal("capped frame lost")
	}
	l.route = directPair
	if !s.refreshRoute(up, down) || s.h.bitrate.Load() != 30000 || !slices.Equal(increase, []int32{30000}) {
		t.Fatal("return to direct did not restore requested ceiling")
	}
	l.err = denied
	if !s.refreshRoute(up, down) || s.h.bitrate.Load() != 5000 || !slices.Equal(restart, []int32{5000, 5000}) {
		t.Fatal("unavailable route was trusted")
	}
	s.publishProfile(videoProfile{144, 3500})
	l.err = nil
	if !s.refreshRoute(up, down) || s.h.bitrate.Load() != 3500 {
		t.Fatal("route release discarded earlier congestion decrease")
	}
	s.publishProfile(videoProfile{60, 25000})
	l.route = turnPair
	if s.refreshRoute(up, func(videoProfile) bool { return false }) || s.desktop.sendVideo(s, []byte{1}) || l.writes != 1 {
		t.Fatal("continued streaming previous profile after hard-cap reopen failed")
	}
}

func TestQualityReplyCarriesActualProfileAndRequestID(t *testing.T) {
	s, l := remoteProfile(t)
	s.publishProfile(videoProfile{30, 5000})
	s.lastRelayLimit = 5000
	request := func(q proto.QualitySettings, ok bool, want videoProfile, ceiling int32) {
		t.Helper()
		if err := s.queueQualitySettings(q.Marshal()); err != nil {
			t.Fatal(err)
		}
		if !s.applyPendingQuality(func(p videoProfile) bool { return ok }, noProfileRestart) {
			t.Fatal("write failed")
		}
		m := l.messages[len(l.messages)-1]
		got, err := proto.ParseQualitySettings(m.Payload)
		wantRate := want.kbps
		if !ok {
			wantRate = 0
		}
		if err != nil || m.Type != proto.CtrlQualityApplied || got != (proto.QualitySettings{ID: q.ID, FPS: uint32(want.fps), Kbps: uint32(wantRate), Color: proto.QualityColorStandard}) || s.activeProfile() != want || s.h.maxBitrate.Load() != ceiling {
			t.Fatalf("request %+v: got %+v / %v, state %+v ceiling %d", q, got, err, s.activeProfile(), s.h.maxBitrate.Load())
		}
	}
	request(proto.QualitySettings{ID: 1, FPS: 144, Kbps: 12500, Color: proto.QualityColorHDR}, true, videoProfile{144, 5000}, 12500)
	request(proto.QualitySettings{ID: 2, Kbps: 1900}, true, videoProfile{144, 1900}, 1900)
	request(proto.QualitySettings{ID: 3, Kbps: 4500}, true, videoProfile{144, 4500}, 4500)
	request(proto.QualitySettings{ID: 4, FPS: 90, Kbps: 30000}, false, videoProfile{144, 4500}, 4500)
	if err := s.queueQuality((proto.QualityChange{ID: 77, Kbps: 8000}).Marshal()); err != nil {
		t.Fatal(err)
	}
	if err := s.queueQualitySettings((proto.QualitySettings{ID: 78, FPS: 60, Kbps: 2000}).Marshal()); err != nil {
		t.Fatal(err)
	}
	got, _ := proto.ParseQualitySettings(l.messages[len(l.messages)-1].Payload)
	if got.ID != 78 || got.Kbps != 0 || got.FPS != 144 {
		t.Fatalf("wrong busy ACK %+v", got)
	}
	s.applyQuality(15, 190000) // legacy collision reports actual bitrate, never replaces ID 77
	if m := l.messages[len(l.messages)-1]; m.Type != proto.CtrlBitrate || binary.LittleEndian.Uint32(m.Payload) != 4500 {
		t.Fatal("wrong legacy busy reply")
	}
	s.requestedRate.Store(7000)
	if !s.applyPendingQuality(func(p videoProfile) bool { return p == (videoProfile{144, 5000}) }, noProfileRestart) {
		t.Fatal("failed original pending request")
	}
	m := l.messages[len(l.messages)-1]
	legacy, _ := proto.ParseQualityChange(m.Payload)
	if m.Type != proto.CtrlQualityResult || legacy != (proto.QualityChange{ID: 77, Kbps: 5000}) || s.h.maxBitrate.Load() != 8000 || s.requestedRate.Load() != 0 {
		t.Fatalf("wrong original ACK %+v", legacy)
	}
	s.applyQuality(60, 50000)
	if s.h.fps.Load() != 144 || !s.applyPendingQuality(func(p videoProfile) bool { return p == (videoProfile{60, 5000}) }, noProfileRestart) || s.h.fps.Load() != 60 || s.h.maxBitrate.Load() != 50000 {
		t.Fatal("legacy control changed cadence early or escaped cap")
	}
	s.applyQuality(90, 0)
	if !s.applyPendingQuality(func(p videoProfile) bool { return p == (videoProfile{90, 5000}) }, noProfileRestart) || s.h.maxBitrate.Load() != 50000 {
		t.Fatal("FPS-only legacy request lost independent ceiling")
	}
	s.reportEncoder("H.264 · 测试")
	msg := l.messages[len(l.messages)-1]
	var pi ident.PeerInfo
	if msg.Type != proto.CtrlPeerInfo || len(msg.Payload) < 4 || json.Unmarshal(msg.Payload[4:], &pi) != nil || pi.RelayMaxKbps != 5000 || pi.ActiveVideoKbps != 5000 || pi.ActiveVideoFPS != 90 {
		t.Fatalf("incomplete policy announcement: %+v", pi)
	}
	s.watchOnly = true
	before := len(l.messages)
	s.applyQuality(90, 10500)
	if s.queueQualitySettings((proto.QualitySettings{ID: 8, FPS: 60, Kbps: 15000}).Marshal()) == nil || s.qualityRequest.Load() != nil || len(l.messages) != before {
		t.Fatal("read-only peer gained control of media")
	}
}

func TestReopenFailureDoesNotCertifyRequestedFPS(t *testing.T) {
	s, l := remoteProfile(t)
	l.route = directPair
	s.enc = &media.Encoder{}
	s.capW, s.capH = 320, 192
	s.pacing, _ = primeStream(t)
	var opened []videoProfile
	opener := func(w, h, fps, kbps int) (*media.Encoder, error) {
		if w != 320 || h != 192 {
			t.Fatal("reopen changed capture dimensions")
		}
		opened = append(opened, videoProfile{int32(fps), int32(kbps)})
		if fps == 144 {
			return nil, denied
		}
		return &media.Encoder{}, nil
	}
	if s.reopenEncoder(videoProfile{144, 30000}, true, opener) || s.enc == nil || !s.needsIDR || s.pacing.verified || s.pacing.pending || !s.pacing.enabled || s.h.fps.Load() != 30 || !slices.Equal(opened, []videoProfile{{144, 30000}, {30, 8000}}) {
		t.Fatalf("rollback state: %+v", opened)
	}
	opened = nil
	l.route = turnPair
	if s.reopenEncoder(videoProfile{144, 5000}, true, opener) || s.enc != nil || len(opened) != 1 {
		t.Fatalf("restored forbidden rate: %+v", opened)
	}
}

func TestAdaptiveRequestResamplesBothCeilings(t *testing.T) {
	s, l := remoteProfile(t)
	s.lastRelayLimit = 5000
	s.publishProfile(videoProfile{60, 5000})
	s.h.maxBitrate.Store(20000)
	accept := func(p videoProfile) bool { return p.fps == 60 && (s.relayLimit() == 0 || p.kbps <= 5000) }
	loss := proto.StatsReport{LossMilliPercent: 21}
	s.adaptBitrate(loss)
	s.adaptBitrate(loss)
	if k := s.requestedRate.Load(); k != 4400 {
		t.Fatalf("small capped stream failed to back off; queued=%d", k)
	}
	s.applyRequestedBitrate(accept, noProfileRestart)
	if s.activeProfile() != (videoProfile{60, 4400}) || s.h.maxBitrate.Load() != 20000 {
		t.Fatal("congestion rewrote the independent ceiling")
	}
	s.bwPrevAt = time.Now()
	s.bwKbpsNow = 4200
	s.adaptBitrate(proto.StatsReport{RTTMs: 30})
	if got := s.requestedRate.Load(); got != 4752 {
		t.Fatalf("expected healthy sample increase; got %d", got)
	}
	s.applyRequestedBitrate(accept, noProfileRestart)
	l.route = directPair
	s.requestedRate.Store(18000)
	l.route = turnPair
	s.applyRequestedBitrate(accept, noProfileRestart)
	if s.h.bitrate.Load() != 5000 {
		t.Fatal("applied stale direct-route adaptation")
	}
	s.requestedRate.Store(4000)
	s.applyRequestedBitrate(func(videoProfile) bool { return false }, noProfileRestart)
	m := l.messages[len(l.messages)-1]
	if s.h.bitrate.Load() != 5000 || m.Type != proto.CtrlBitrate || binary.LittleEndian.Uint32(m.Payload) != 5000 {
		t.Fatal("adaptive encoder failure reported as success")
	}
	s.h.maxBitrate.Store(2900)
	s.requestedRate.Store(4800)
	s.applyRequestedBitrate(accept, noProfileRestart)
	if s.h.bitrate.Load() != 2900 {
		t.Fatal("queued rate escaped the new user ceiling")
	}
}

func TestLANSessionsRestoreStartupProfile(t *testing.T) {
	h := &Host{}
	h.fps.Store(60)
	h.bitrate.Store(25000)
	h.maxBitrate.Store(25000)
	for _, tier := range []videoProfile{{144, 9200}, {30, 1200}} {
		func() {
			defer h.preserveVideoDefaults()()
			s := &session{h: h}
			if s.relayLimit() != 0 || s.activeProfile() != (videoProfile{60, 25000}) || h.maxBitrate.Load() != 25000 {
				t.Fatal("previous LAN session leaked into startup")
			}
			s.publishProfile(tier)
			h.maxBitrate.Store(tier.kbps * 2)
		}()
	}
	if h.fps.Load() != 60 || h.bitrate.Load() != 25000 || h.maxBitrate.Load() != 25000 {
		t.Fatal("listener defaults not restored")
	}
}

func TestHardCapFailureClosesSession(t *testing.T) {
	s, l := remoteProfile(t)
	link := nat.NewSwitchLink(l, false)
	defer link.Close()
	s.desktop.peer = link
	// Non-nil sentinels to enter the normal loop; the failing route is checked
	// before the first native capture, encoder submission, input or audio action.
	s.cap = &media.Capture{}
	s.enc = &media.Encoder{}
	readDone := make(chan error, 1)
	go func() { readDone <- s.desktopControlLoop(t.Context()) }()
	var attempted videoProfile
	s.runVideoLoop(func(videoProfile) bool { t.Fatal("soft reconfigure instead of flush"); return true }, func(p videoProfile) bool { attempted = p; return false })
	select {
	case err := <-readDone:
		if !errors.Is(err, nat.ErrDesktopClosed) {
			t.Fatalf("control reader: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("control reader frozen after failed cap reopen")
	}
	if attempted != (videoProfile{30, 5000}) || l.writes != 0 {
		t.Fatalf("unexpected reopen/video output: %+v / %d", attempted, l.writes)
	}
	select {
	case <-l.Done():
	default:
		t.Fatal("active underlying transport still open")
	}
	joined := false
	s.finishStreaming(link.Close, func() { joined = true })
	if !joined || !s.stop.Load() || !s.inputStopped {
		t.Fatal("failed cap left session workers or input active")
	}
}

func noProfileRestart(videoProfile) bool { return false }

func TestOpenProfileRechecksICEAfterNativeOpen(t *testing.T) {
	for _, allow := range []bool{true, false} {
		s, l := remoteProfile(t)
		l.route = directPair
		var rates []int
		err := s.openProfileEncoder(320, 192, func(w, h, fps, kbps int) (*media.Encoder, error) {
			rates = append(rates, kbps)
			l.route = turnPair // deterministic switch while OpenEncoder is blocked
			if kbps == 5000 && !allow {
				return nil, denied
			}
			return &media.Encoder{}, nil
		})
		if (err == nil) != allow || (s.enc != nil) != allow || !slices.Equal(rates, []int{8000, 5000}) || l.writes != 0 || len(l.messages) != 0 {
			t.Fatalf("rates=%v allow=%v err=%v", rates, allow, err)
		}
		if allow && (s.activeProfile() != (videoProfile{30, 5000}) || s.h.maxBitrate.Load() != 8000 || s.lastRelayLimit != 5000 || !s.needsIDR) {
			t.Fatal("initial server profile exposed the former direct rate")
		}
	}
}

func TestMidApplyRouteTighteningBeforeReply(t *testing.T) {
	for _, path := range []string{"settings", "change-v1", "legacy", "adaptive", "route-release"} {
		t.Run(path, func(t *testing.T) {
			s, l := remoteProfile(t)
			l.route = directPair
			s.publishProfile(videoProfile{30, 5000}) // equal to the cap, but the in-flight native setter already raised it
			s.h.maxBitrate.Store(12500)
			var profiles []videoProfile
			set := func(p videoProfile) bool {
				profiles = append(profiles, p)
				l.route = turnPair
				return true
			}
			restart := func(p videoProfile) bool {
				if s.activeProfile() != (videoProfile{30, 5000}) || len(l.messages) != 0 {
					t.Fatal("certified the direct-rate encoder before reopening")
				}
				profiles = append(profiles, p)
				s.encoderBoundary()
				return true
			}
			fps := int32(30)
			var ok bool
			switch path {
			case "settings":
				fps = 144
				if err := s.queueQualitySettings((proto.QualitySettings{ID: 74, FPS: 144, Kbps: 12500}).Marshal()); err != nil {
					t.Fatal(err)
				}
				ok = s.applyPendingQuality(set, restart)
			case "change-v1":
				if err := s.queueQuality((proto.QualityChange{ID: 74, Kbps: 12500}).Marshal()); err != nil {
					t.Fatal(err)
				}
				ok = s.applyPendingQuality(set, restart)
			case "legacy":
				fps = 90
				s.applyQuality(90, 12500)
				ok = s.applyPendingQuality(set, restart)
			case "adaptive":
				s.requestedRate.Store(12500)
				ok = s.applyRequestedBitrate(set, restart)
			case "route-release":
				s.lastRelayLimit = 5000
				ok = s.refreshRoute(set, restart)
			}
			if !ok || !slices.Equal(profiles, []videoProfile{{fps, 12500}, {fps, 5000}}) || !s.needsIDR || s.activeProfile() != (videoProfile{fps, 5000}) || s.h.maxBitrate.Load() != 12500 || s.lastRelayLimit != 5000 {
				t.Fatalf("%s: native profiles %v, active=%v", path, profiles, s.activeProfile())
			}
			if path == "route-release" {
				return
			}
			if len(l.messages) != 1 {
				t.Fatal("missing or duplicate ACK")
			}
			m := l.messages[0]
			switch path {
			case "settings":
				q, e := proto.ParseQualitySettings(m.Payload)
				if e != nil || m.Type != proto.CtrlQualityApplied || q.ID != 74 || q.FPS != 144 || q.Kbps != 5000 {
					t.Fatalf("settings ACK: %+v / %v", q, e)
				}
			case "change-v1":
				q, e := proto.ParseQualityChange(m.Payload)
				if e != nil || m.Type != proto.CtrlQualityResult || q.ID != 74 || q.Kbps != 5000 {
					t.Fatalf("v1 ACK: %+v / %v", q, e)
				}
			default:
				if m.Type != proto.CtrlBitrate || binary.LittleEndian.Uint32(m.Payload) != 5000 {
					t.Fatal("stale rate echo")
				}
			}
		})
	}
}

func TestMidApplyHardFailureClosesSession(t *testing.T) {
	s, l := remoteProfile(t)
	l.route = directPair
	s.publishProfile(videoProfile{30, 5000})
	s.cap, s.enc = &media.Capture{}, &media.Encoder{} // non-nil only: no native capture is reached
	if err := s.queueQualitySettings((proto.QualitySettings{ID: 88, FPS: 144, Kbps: 12500}).Marshal()); err != nil {
		t.Fatal(err)
	}
	var rates []int32
	s.runVideoLoop(func(p videoProfile) bool { rates = append(rates, p.kbps); l.route = turnPair; return true }, func(p videoProfile) bool { rates = append(rates, p.kbps); return false })
	select {
	case <-l.Done():
	default:
		t.Fatal("hard failure left the active link alive")
	}
	if l.writes != 0 || len(l.messages) != 1 || !slices.Equal(rates, []int32{12500, 5000}) {
		t.Fatalf("writes=%d ACKs=%d rates=%v", l.writes, len(l.messages), rates)
	}
	q, err := proto.ParseQualitySettings(l.messages[0].Payload)
	if err != nil || l.messages[0].Type != proto.CtrlQualityApplied || q.ID != 88 || q.Kbps != 0 || q.FPS != 30 || s.activeProfile() != (videoProfile{30, 5000}) || s.h.maxBitrate.Load() != 8000 {
		t.Fatalf("hard failure certified unapplied settings: %+v / %v", q, err)
	}
}

func TestHighFPSCaptureCadenceNoBufferedBurst(t *testing.T) {
	var c captureCadence
	now := time.Unix(1, 0)
	for _, hz := range []int32{30, 60, 90, 144, 30} {
		if d := c.reserve(now, hz); d != 0 {
			t.Fatalf("first opportunity %d: %v", hz, d)
		}
		period := time.Second / time.Duration(hz)
		for range 8 {
			now = now.Add(period / 3) // work; the encoder may return no AU
			wait := c.reserve(now, hz)
			if wait != period-period/3 {
				t.Fatalf("%d Hz: waited %v", hz, wait)
			}
			now = now.Add(wait)
		}
		now = now.Add(12 * period)
		if d := c.reserve(now, hz); d != 0 {
			t.Fatal("could not recover after stall")
		}
		if d := c.reserve(now, hz); d != period {
			t.Fatal("catch-up burst after stall")
		}
	}
}

func TestAdaptiveHostNeedsConsecutiveLoss(t *testing.T) {
	for _, middle := range []proto.StatsReport{{RTTMs: 100}, {LossMilliPercent: 1001}, {}} {
		s, l := remoteProfile(t)
		l.route = directPair
		s.publishProfile(videoProfile{60, 10000})
		s.h.maxBitrate.Store(20000)
		s.bwPrevAt = time.Now()
		s.bwKbpsNow = 9000
		loss := proto.StatsReport{LossMilliPercent: 21}
		s.adaptBitrate(loss)
		s.adaptBitrate(middle)
		s.adaptBitrate(loss)
		if s.requestedRate.Load() != 0 {
			t.Fatalf("unrelated losses joined or unknown RTT treated as low: %+v", middle)
		}
		s.adaptBitrate(loss)
		if got := s.requestedRate.Load(); got != 8800 {
			t.Fatal("real run of losses not acted on", got)
		}
	}
}

func TestAdaptiveHostLongIdleSplitsLoss(t *testing.T) {
	s, l := remoteProfile(t)
	l.route = directPair
	s.publishProfile(videoProfile{60, 10000})
	s.h.maxBitrate.Store(20000)
	loss := proto.StatsReport{LossMilliPercent: 100}
	s.adaptBitrate(loss)
	s.bwPrevAt = time.Now().Add(-20 * time.Second)
	s.adaptBitrate(loss)
	if s.requestedRate.Load() != 0 {
		t.Fatal("joined unrelated loss reports across idle period")
	}
	s.bwPrevAt = time.Now().Add(-2 * time.Second)
	s.adaptBitrate(loss)
	if got := s.requestedRate.Load(); got != 8800 {
		t.Fatal("ignored adjacent sparse loss samples", got)
	}
}
