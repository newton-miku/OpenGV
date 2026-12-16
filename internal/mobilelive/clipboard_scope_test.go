package mobilelive

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"opengv/internal/desktopcore"
	"opengv/internal/proto"
)

func openClipboardLAN(t *testing.T) (*Session, *scriptLink) {
	t.Helper()
	l := newScript()
	s, err := OpenWith(t.Context(), l, desktopcore.MediaSetup{
		Displays: []proto.DisplayDesc{{Primary: 1}},
		Server:   proto.ServerInfo{Width: 158, Height: 92, FPS: 30},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s, l
}

func expectClipboardBlocked(t *testing.T, s *Session, l *scriptLink) {
	t.Helper()
	if s.SetClipboardSync(true) || s.SendClipboard("must not reach the host") {
		t.Fatal("clipboard operation admitted")
	}
	s.receiveClipboard(clipBlob("must not reach the phone"))
	st := s.ClipboardSync()
	if st.Available || st.Enabled || st.Pending != 0 || s.NextClipboard() != "" || len(l.sent) != 0 {
		t.Fatalf("restricted clipboard: %+v, messages %d", st, len(l.sent))
	}
}

func TestClipboardLANNeedsFirstValidScopeReport(t *testing.T) {
	s, l := openClipboardLAN(t)
	presentClipboard(t, s)
	expectClipboardBlocked(t, s, l)
	for _, b := range [][]byte{
		nil, {2, 0, 0, 0, '{'}, append(peerAnnounce("{}"), 0),
		peerAnnounce("null"), peerAnnounce("[]"), peerAnnounce("{"),
		peerAnnounce(`{"limitedAssist":null}`), peerAnnounce(`{"limitedAssist":"false"}`),
		peerAnnounce(`{"limitedAssist":false,"maxQualityFps":-1}`),
		peerAnnounce("{\"deviceName\":\"\xff\"}"), peerAnnounce(strings.Repeat(" ", 8191) + "{}"),
	} {
		if s.peerInfo(b) {
			t.Fatal("malformed scope report accepted")
		}
		expectClipboardBlocked(t, s, l)
	}
	// Old hosts do not echo clipboardTextOnly or advertise textInputV1.
	if !s.peerInfo(peerAnnounce(`{}`)) || !s.ClipboardSync().Available || s.ClipboardSync().Enabled {
		t.Fatal("a valid legacy report did not make opt-in available")
	}
	if !s.SetClipboardSync(true) || !s.SendClipboard("文字") ||
		!bytes.Equal(l.expect(t, proto.CtrlClipText), clipBlob("文字")) {
		t.Fatal("legacy full control required an unrelated feature flag")
	}
	if !s.SetClipboardSync(false) || !s.peerInfo(peerAnnounce(`{"clipboardTextOnly":true}`)) ||
		s.ClipboardSync().Enabled || s.SendClipboard("no consent") || len(l.sent) != 0 {
		t.Fatal("a preference or statistics report opted the user back in")
	}
}

func TestClipboardLANWatchAndLimitedStayRestricted(t *testing.T) {
	for _, tc := range []struct {
		name   string
		report string
	}{
		{"watch", `{}`},
		{"limited", `{"limitedAssist":true,"textInputV1":true}`},
		{"repeated key", `{"limitedAssist":true,"limitedAssist":false}`},
		{"denial after invalid field", `{"limitedAssist":null,"limitedAssist":true}`},
		{"bad optional reading", `{"limitedAssist":true,"maxQualityFps":"unknown"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, l := openClipboardLAN(t)
			if tc.name == "watch" {
				s.RestrictClipboard()
			}
			s.peerInfo(peerAnnounce(tc.report))
			presentClipboard(t, s)
			expectClipboardBlocked(t, s, l)
			for _, report := range []string{`{}`, `{"limitedAssist":false,"qualitySettingsV1":true}`} {
				if !s.peerInfo(peerAnnounce(report)) {
					t.Fatal("unrelated peer metadata was lost")
				}
				expectClipboardBlocked(t, s, l)
			}
			if !s.State().QualitySupported || !s.SetClipboardSyncAt(0, false) {
				t.Fatal("restricted session lost unrelated capabilities or opt-out")
			}
		})
	}
}

func TestClipboardLANControlLoopRevokesQueue(t *testing.T) {
	s, l := openClipboardLAN(t)
	presentClipboard(t, s)
	done := startReader(t, s)
	defer joinReader(t, s, done)
	l.host(proto.CtrlPeerInfo, peerAnnounce(`{"deviceName":"legacy"}`))
	waitFor(t, func() bool { return s.ClipboardSync().Available })
	if !s.SetClipboardSync(true) {
		t.Fatal("full session refused sync")
	}
	l.host(proto.CtrlClipImage, proto.Blob([]byte("legacy image")))
	l.host(proto.CtrlClipText, clipBlob("queued"))
	waitFor(t, func() bool { return s.ClipboardSync().Pending == 1 })
	l.host(proto.CtrlPeerInfo, peerAnnounce(`{"limitedAssist":true}`))
	l.host(proto.CtrlClipText, clipBlob("denied"))
	l.host(proto.CtrlPeerInfo, peerAnnounce(`{"textInputV1":true}`))
	waitFor(t, func() bool { return s.State().TextInputV1 })
	expectClipboardBlocked(t, s, l)
	if st := s.ClipboardSync(); st.Received != 1 || st.Rejected != 0 || st.Limit != MaxClipboardBytes {
		t.Fatal(st)
	}
}

func TestClipboardTransportByteLimits(t *testing.T) {
	for _, lan := range []bool{false, true} {
		name, limit := "account", proto.DesktopClipboardBytes
		if lan {
			name, limit = "LAN", MaxClipboardBytes
		}
		t.Run(name, func(t *testing.T) {
			var s *Session
			var l *scriptLink
			if lan {
				s, l = openClipboardLAN(t)
				s.peerInfo(peerAnnounce(`{"limitedAssist":false}`))
			} else {
				s, l = openScript(t, nil)
			}
			if st := s.ClipboardSync(); st.Available || st.Limit != limit || s.SetClipboardSync(true) {
				t.Fatal("unpresented status", st)
			}
			e := presentClipboard(t, s)
			if !s.SetClipboardSyncAt(e, true) {
				t.Fatal("clipboard consent refused")
			}
			const suffix = "中文🙂"
			exact := strings.Repeat("a", limit-len(suffix)) + suffix
			if s.SendClipboardAt(e, "x"+exact) || len(l.sent) != 0 {
				t.Fatal("oversize text leaked or was truncated")
			}
			if !s.SendClipboardAt(e, exact) || !bytes.Equal(l.expect(t, proto.CtrlClipText), clipBlob(exact)) {
				t.Fatal("exact UTF-8 byte budget was not honored")
			}
			s.receiveClipboard(clipBlob("x" + exact))
			s.receiveClipboard(clipBlob(exact))
			if s.NextClipboard() != exact || s.NextClipboard() != "" {
				t.Fatal("wrong inbound boundary or lost following text")
			}
			if st := s.ClipboardSync(); st.Sent != 1 || st.Received != 1 || st.Rejected != 1 || st.Limit != limit || !st.Available || !st.Enabled {
				t.Fatal(st)
			}
		})
	}
}

func TestClipboardRevokeDuringPresentationLoss(t *testing.T) {
	s, l := openScript(t, nil)
	e := presentClipboard(t, s)
	if s.SetClipboardSyncAt(e-1, true) || !s.SetClipboardSyncAt(e, true) || s.SendClipboardAt(e-1, "stale") {
		t.Fatal("wrong epoch admitted")
	}
	s.receiveClipboard(clipBlob("old display"))
	s.peerInfo(peerAnnounce(`{"displaySwitchV1":true}`))
	if !s.SwitchDisplay(e, 0) {
		t.Fatal("switch")
	}
	req, err := proto.ParseDisplaySwitchRequest(l.expect(t, proto.CtrlDisplaySwitch))
	if err != nil {
		t.Fatal(err)
	}
	next := s.State().Epoch
	if st := s.ClipboardSync(); next == e || st.Available || !st.Enabled || st.Pending != 0 || s.NextClipboard() != "" ||
		s.SendClipboardAt(next, "waiting") || s.SetClipboardSyncAt(next, true) {
		t.Fatal("old consent reached a pending display")
	}
	s.receiveClipboard(clipBlob("during switch"))
	if !s.SetClipboardSyncAt(e, false) || s.ClipboardSync().Enabled {
		t.Fatal("opt-out required the latest frame")
	}
	if err := s.receipt(proto.DisplaySwitchResult{ID: req.ID, Index: 0, Width: 158, Height: 92, FirstFrame: 2}); err != nil {
		t.Fatal(err)
	}
	feed(t, s, 2, join(sps, pps, idr))
	confirm(t, s, issued(t, s))
	if !s.ClipboardSync().Available || s.ClipboardSync().Enabled || s.SetClipboardSyncAt(e, true) ||
		s.SendClipboardAt(next, "not re-enabled") || !s.SetClipboardSyncAt(next, true) ||
		s.NextClipboard() != "" || s.SendClipboardAt(e, "stale") || len(l.sent) != 0 {
		t.Fatal("re-presentation revived old data or admitted stale consent")
	}
	s.receiveClipboard(clipBlob("new display"))
	s.Close()
	expectClipboardBlocked(t, s, l)
	if s.SetClipboardSyncAt(next, false) {
		t.Fatal("closed session remained addressable")
	}
}

// Done is consulted under mu at the initial admission check. Use it as a
// deterministic barrier before the sender can acquire wire, without sleeps.
type clipboardCheckLink struct {
	*scriptLink
	checked chan struct{}
}

func (l *clipboardCheckLink) Done() <-chan struct{} {
	select {
	case l.checked <- struct{}{}:
	default:
	}
	return l.scriptLink.Done()
}

func queueClipboardWrite(t *testing.T, s *Session, l *scriptLink, e int64) <-chan bool {
	t.Helper()
	grant := s.ClipboardSync().Grant
	checked := make(chan struct{}, 1)
	s.link = &clipboardCheckLink{l, checked}
	s.wire.Lock()
	result := make(chan bool, 1)
	go func() { result <- s.SendClipboardForGrant(e, grant, "stale") }()
	select {
	case <-checked:
	case <-time.After(time.Second):
		s.wire.Unlock()
		t.Fatal("send did not reach the consent check")
	}
	return result // caller releases wire once the opt-in has changed
}

func TestClipboardQueuedWriteCannotCrossOptOut(t *testing.T) {
	s, l := openScript(t, nil)
	e := presentClipboard(t, s)
	if !s.SetClipboardSyncAt(e, true) {
		t.Fatal("opt-in")
	}
	result := queueClipboardWrite(t, s, l, e)
	changed := make(chan bool, 1)
	go func() { changed <- s.SetClipboardSyncAt(0, false) && s.SetClipboardSyncAt(e, true) }()
	select {
	case ok := <-changed:
		s.wire.Unlock()
		if !ok {
			t.Fatal("opt-out or re-enable failed")
		}
	case <-time.After(time.Second):
		s.wire.Unlock()
		t.Fatal("opt-out waited on the wire")
	}
	if <-result || len(l.sent) != 0 || s.ClipboardSync().Sent != 0 {
		t.Fatal("a previous opt-in's queued write crossed off -> on")
	}
	if !s.SendClipboardAt(e, "new") || !bytes.Equal(l.expect(t, proto.CtrlClipText), clipBlob("new")) {
		t.Fatal("fresh copy unavailable after re-enable")
	}
}

func TestClipboardGrantFencesDelayedCallsBeforeNativeEntry(t *testing.T) {
	s, l := openScript(t, nil)
	e := presentClipboard(t, s)
	if !s.SetClipboardSyncAt(e, true) {
		t.Fatal("opt-in")
	}
	first := s.ClipboardSync()
	s.receiveClipboard(clipBlob("previous"))
	if first.Grant <= 0 || first.Epoch != e || s.NextClipboardForGrant(e, first.Grant) != "previous" {
		t.Fatal("initial grant not usable")
	}
	if !s.SetClipboardSyncAt(0, false) || s.ClipboardSync().Grant != 0 || !s.SetClipboardSyncAt(e, true) {
		t.Fatal("opt-out or re-enable failed")
	}
	next := s.ClipboardSync()
	if next.Grant <= 0 || next.Grant == first.Grant || next.Epoch != e {
		t.Fatal("grant reused after opt-out")
	}
	s.receiveClipboard(clipBlob("current"))
	for _, stale := range [][2]int64{{e, first.Grant}, {e, 0}, {e, -1}, {e + 1, next.Grant}} {
		if s.SendClipboardForGrant(stale[0], stale[1], "old") || s.NextClipboardForGrant(stale[0], stale[1]) != "" {
			t.Fatal("stale work reached a new grant")
		}
	}
	if len(l.sent) != 0 || s.NextClipboardForGrant(e, next.Grant) != "current" ||
		!s.SendClipboardForGrant(e, next.Grant, "fresh") || !bytes.Equal(l.expect(t, proto.CtrlClipText), clipBlob("fresh")) {
		t.Fatal("new queue or wire contents changed")
	}
	// A late peer denial after dequeue must be visible at the final UI check.
	s.peerInfo(peerAnnounce(`{"limitedAssist":true}`))
	if st := s.ClipboardSync(); st.Grant != 0 || st.Available || st.Enabled {
		t.Fatal("a popped clipboard item retained native authority")
	}
}

func TestClipboardShutdownRevokesBeforeWaitingOnWire(t *testing.T) {
	s, l := openScript(t, nil)
	e := presentClipboard(t, s)
	if !s.SetClipboardSyncAt(e, true) {
		t.Fatal("opt-in")
	}
	sending := queueClipboardWrite(t, s, l, e)
	done := make(chan struct{})
	go func() { s.Close(); close(done) }()
	func() {
		defer s.wire.Unlock()
		waitFor(t, func() bool { return s.ClipboardSync().Grant == 0 })
	}()
	<-done
	if <-sending || len(l.sent) != 0 {
		t.Fatal("clipboard write escaped while closing")
	}
}

func TestClipboardLateRestrictionCancelsAccountWrite(t *testing.T) {
	s, l := openScript(t, nil)
	e := presentClipboard(t, s)
	if !s.SetClipboardSyncAt(e, true) {
		t.Fatal("account required an extra LAN report")
	}
	s.receiveClipboard(clipBlob("queued"))
	result := queueClipboardWrite(t, s, l, e)
	s.peerInfo(peerAnnounce(`{"limitedAssist":true}`))
	s.peerInfo(peerAnnounce(`{"limitedAssist":false}`))
	s.wire.Unlock()
	if <-result || s.ClipboardSync().Sent != 0 {
		t.Fatal("queued account text sent after restriction")
	}
	expectClipboardBlocked(t, s, l)
}
