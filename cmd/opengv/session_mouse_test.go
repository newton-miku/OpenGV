package main

import (
	"encoding/json"
	"image"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"opengv/internal/desktopui"
	"opengv/internal/ident"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

func TestSmartMousePeerReportScope(t *testing.T) {
	for _, tc := range []struct {
		name                string
		link                *liveLink
		authorized, allowed bool
	}{
		{"before consent", &liveLink{}, false, false},
		{"watch", &liveLink{watchOnly: true}, true, false},
		{"stream", &liveLink{videoOnly: true}, true, false},
		{"LAN", &liveLink{}, true, true},
		{"account", &liveLink{desktop: &nat.DesktopPeer{}}, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &livePresenter{schedule: func(func()) {}}
			tc.link.presenter = p
			m := &p.model
			m.quality.authorized = tc.authorized
			m.displays = []string{"First", "Second"}
			m.videoReady = true
			report := func(smart bool, display uint32) {
				body, _ := json.Marshal(ident.PeerInfo{SmartMouseV1: smart, RelativeDisplay: display, LimitedAssist: true})
				tc.link.applyPeerInfo(body)
			}
			report(true, 2)
			if !m.mouseDeadline().IsZero() {
				t.Fatal("another monitor acquired mouse")
			}
			m.displayIndex = 1
			if m.smartMouse != tc.allowed || time.Now().Before(m.mouseDeadline()) != tc.allowed {
				t.Fatal("incorrect scope")
			}
			m.displayBusy = true
			if !m.mouseDeadline().IsZero() {
				t.Fatal("switch in flight")
			}
			m.displayBusy = false
			for _, bad := range []uint32{0, 3, 0xffffffff} {
				report(true, bad)
				if !m.relativeUntil.IsZero() {
					t.Fatal("invalid display renewed hint")
				}
			}
			report(false, 2)
			if !m.mouseDeadline().IsZero() {
				t.Fatal("legacy hint")
			}
		})
	}
}

func TestSmartMouseHighRateInput(t *testing.T) {
	q := newLiveInputQueue(24)
	s := &desktopui.Session{
		Frame: ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 640, 480))), FrameWidth: 640, FrameHeight: 480,
		OnCaptureMouse: func(bool) bool { return true }, OnInput: q.handle, OnInputReset: q.reset,
	}
	w := ui.NewTester(s.View, 960, 640)
	w.SetFocused(true)
	s.SetMouseScene(true, time.Now().Add(time.Minute))
	w.ClickAt(ui.Point{X: 480, Y: 340})
	if q.count != 0 {
		t.Fatal("first click leaked")
	}
	w.CodeDown(0, ui.CodeKeyW)
	for range 8000 {
		s.RawMouse(36, -8)
	}
	w.PressButton(ui.Point{X: 480, Y: 340}, 1, 1)
	s.RawMouse(-6, 7)
	w.ReleaseButton(ui.Point{X: 480, Y: 340}, 1)
	w.CodeUp(0, ui.CodeKeyW)
	var x, y int32
	i := 1
	for ; i < q.count && q.items[i].event.Type == proto.InMouseRel; i++ {
		x += q.items[i].event.P1
		y += q.items[i].event.P2
	}
	if q.overflow || q.count != i+4 || x != 288000 || y != -64000 {
		t.Fatal("lost motion", q.count, x, y)
	}
	want := []proto.InputEvent{
		{Type: proto.InKey, P1: 'W', P2: 0x11, P3: 1},
		{Type: proto.InMouseBtn, P1: 2, P2: 1},
		{Type: proto.InMouseRel, P1: -6, P2: 7},
		{Type: proto.InMouseBtn, P1: 2},
		{Type: proto.InKey, P1: 'W', P2: 0x11},
	}
	for j, index := range []int{0, i, i + 1, i + 2, i + 3} {
		if got := q.items[index].event; got != want[j] {
			t.Fatalf("input %d = %+v; want %+v", index, got, want[j])
		}
	}
	for _, it := range q.items[:q.count] {
		if it.position.Type != 0 || it.event.Type == proto.InMouseAbs {
			t.Fatal("unexpected absolute input")
		}
	}
	w.Key(ui.Shift, ui.KeyEscape)
	s.RawMouse(50, 50)
	if q.count != 0 || q.resetAck == nil {
		t.Fatal("release queued stale motion")
	}
}
