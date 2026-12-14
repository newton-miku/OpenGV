package host

import (
	"encoding/json"
	"net"
	"slices"
	"testing"
	"time"

	"opengv/internal/ident"
	"opengv/internal/media"
	"opengv/internal/proto"
	"opengv/internal/winapi"
)

func mouseTarget(x, y int32) proto.InputEvent {
	return proto.InputEvent{Type: proto.InMouseAbs, P1: x, P2: y}
}

func TestSmartMouseRequiresSustainedLock(t *testing.T) {
	var scene desktopMouseScene
	start := time.Now()
	step := func(ms int, cursor winapi.HiddenPointer, target proto.InputEvent, want bool) {
		t.Helper()
		scene.observe(start.Add(time.Duration(ms)*time.Millisecond), cursor, target, 1920, 1080)
		if scene.relative != want {
			t.Fatalf("at %d ms, relative=%v, want %v", ms, scene.relative, want)
		}
	}
	var visible winapi.HiddenPointer
	var idle proto.InputEvent
	ordinary := winapi.HiddenPointer{Window: 5, CenterX: 960, CenterY: 540}
	center := ordinary
	center.Centered = true
	lock := ordinary
	lock.Confined = true
	step(0, ordinary, idle, false)
	step(200, ordinary, mouseTarget(400, 400), false) // hidden while typing
	step(300, center, idle, false)
	step(1500, center, mouseTarget(32767, 32767), false) // fullscreen video at rest
	step(2200, center, idle, false)
	step(2240, lock, idle, false)
	step(2260, visible, idle, false) // transient drag/animation
	step(2300, lock, idle, false)
	step(2340, lock, idle, false)
	step(2370, lock, idle, true)
	step(2380, visible, idle, false) // immediate pause menu
	step(2410, center, idle, false)
	step(2450, center, mouseTarget(0, 0), false) // game returned from top-left
	step(2530, center, idle, true)
	step(3030, center, idle, true)
	step(3070, ordinary, idle, true) // between game frames
	step(3110, center, idle, true)
	step(3320, ordinary, idle, false)
	step(3380, lock, idle, false)
	step(3470, lock, idle, true)
	center.Window = 9
	step(3480, center, mouseTarget(123, 456), false) // focus moved to another app
	step(3800, center, idle, false)
	ordinary.Window = center.Window
	step(3840, ordinary, mouseTarget(123, 456), false)
	step(3880, center, idle, false) // game re-centered after the last sample
	step(3950, center, idle, true)
	step(4100, visible, idle, false)
	step(4200, ordinary, idle, false)
	step(4250, ordinary, mouseTarget(123, 456), false)
	step(4500, center, idle, false) // an unrelated later return is not evidence
	step(4800, center, idle, false)
}

func TestSmartMouseReportAndConsent(t *testing.T) {
	s, link := remoteProfile(t)
	fixture, _ := newShutdownSession(false)
	s.inputOps = fixture.inputOps
	s.setActiveDisplay(1, media.Display{X: -1920, Width: 1920, Height: 1080})
	calls := 0
	s.inputOps.observe = func(x, y, w, h int) winapi.HiddenPointer {
		calls++
		if x != -1920 || y != 0 || w != 1920 || h != 1080 {
			t.Fatal("wrong screen")
		}
		return winapi.HiddenPointer{Window: 17, Confined: true}
	}
	wantTag := ""
	check := func(smart bool, display uint32) {
		t.Helper()
		s.reportEncoder("fixture")
		m := link.messages[len(link.messages)-1]
		var pi ident.PeerInfo
		if m.Type != proto.CtrlPeerInfo || json.Unmarshal(m.Payload[4:], &pi) != nil || pi.SmartMouseV1 != smart || pi.RelativeDisplay != display || pi.GameTag != wantTag {
			t.Fatalf("peer hint %+v", pi)
		}
	}
	check(false, 0)
	now := time.Now()
	if s.updateMouseScene(now) || calls != 0 {
		t.Fatal("legacy session sampled cursor")
	}
	s.smartMouse = true
	s.watchOnly = true
	check(false, 0)
	if s.updateMouseScene(now) || calls != 0 {
		t.Fatal("viewer sampled cursor")
	}
	s.watchOnly = false
	if s.updateMouseScene(now) || s.updateMouseScene(now.Add(time.Millisecond)) || calls != 1 {
		t.Fatal("unnecessary traffic or polling")
	}
	if !s.updateMouseScene(now.Add(100*time.Millisecond)) || calls != 2 {
		t.Fatal("missing mode edge")
	}
	check(true, 2)
	s.mouseScene.tag = "0123456789abcdef0123456789abcdef"
	check(true, 2)
	s.gameLayout.Store(true)
	s.mouseScene.checked = true
	wantTag = s.mouseScene.tag
	check(true, 2)
	wantTag = ""
	if s.updateMouseScene(now.Add(200*time.Millisecond)) || !s.updateMouseScene(now.Add(1300*time.Millisecond)) {
		t.Fatal("bad lease cadence")
	}
	s.apps = &appWindowHub{prompt: true}
	before := calls
	if !s.updateMouseScene(now.Add(1500*time.Millisecond)) || calls != before {
		t.Fatal("consent prompt did not suspend detection")
	}
	check(true, 0)
	s.apps.prompt = false
	s.inputOwner = proto.WindowStream{ID: 2, Stream: 1}
	if s.updateMouseScene(now.Add(1600*time.Millisecond)) || calls != before {
		t.Fatal("app proxy was treated as desktop")
	}
}

func TestSmartMouseLimitedLANInput(t *testing.T) {
	s, effects := newShutdownSession(false)
	s.limitedAssist, s.smartMouse = true, true
	var peer net.Conn
	s.c, peer = net.Pipe()
	defer s.c.Close()
	defer peer.Close()
	if err := peer.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	s.inputOps.absolute = func(x, y int) {
		if x == 0 && y == 32768 {
			effects.add("point")
		}
	}
	s.inputOps.relative = func(x, y int) {
		if x == 487 && y == -317 {
			effects.add("turn")
		}
	}
	done := make(chan struct{})
	go func() { defer close(done); s.controlLoop() }()
	for _, e := range []proto.InputEvent{
		{Type: proto.InMouseAbs, P2: 32768},
		{Type: proto.InMouseRel, P1: 487, P2: -317},
		{Type: proto.InKey, P1: 'W', P2: 0x11, P3: 1},
		{Type: proto.InKey, P1: 'W', P2: 0x11},
	} {
		if err := proto.WriteMsg(peer, proto.CtrlInputEvent, e.Marshal()); err != nil {
			t.Fatal(err)
		}
	}
	s.inputMu.Lock()
	s.inputOps.text = func(value string) { effects.add(value) }
	s.inputMu.Unlock()
	if err := proto.WriteMsg(peer, proto.CtrlTextInput, proto.Blob([]byte("中文🙂"))); err != nil {
		t.Fatal(err)
	}
	// No host clip is needed; restricted LAN still declines this separate control.
	if err := proto.WriteMsg(peer, proto.CtrlSetMouseMode, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("unexpected host mode command accepted")
	}
	if !slices.Equal(effects.snapshot(), []string{"point", "turn", "key 87 17 true false", "key 87 17 false false", "中文🙂"}) || s.mouseTarget != mouseTarget(0, 32768) || s.mouseRelative {
		t.Fatal(effects.snapshot(), s.mouseTarget)
	}
}

func TestSmartMouseGameTag(t *testing.T) {
	a, b := make([]byte, 32), make([]byte, 32)
	b[0] = 1
	tag := gameTag(a, "A.exe")
	if len(tag) != 32 || tag != gameTag(a, "a.EXE") || tag == gameTag(b, "A.exe") || tag == gameTag(a, "B.exe") || gameTag(nil, "A.exe") != "" || gameTag(a, "") != "" {
		t.Fatal("game binding scope")
	}
}
