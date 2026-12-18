package main

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"opengv/internal/desktopui"
	"opengv/internal/proto"
)

func TestLiveInputRelativeMotionClampsAndSkipsZero(t *testing.T) {
	move := func(dx, dy int32, button int, inside bool) desktopui.SessionInput {
		return desktopui.SessionInput{
			Event:  ui.InputEvent{Kind: desktopui.InputPointerMove, Pointer: ui.PointerMouse, Button: button},
			Rel:    true,
			DX:     dx,
			DY:     dy,
			Inside: inside,
		}
	}

	item, ok := liveInputFromUI(move(5, -3, -1, true), 99)
	if !ok || item.event != (proto.InputEvent{Type: proto.InMouseRel, P1: 5, P2: -3}) {
		t.Fatalf("relative move = %+v ok=%t, want InMouseRel 5,-3", item.event, ok)
	}
	if item.position.Type != 0 {
		t.Fatalf("relative move carried an absolute position: %+v", item.position)
	}

	item, ok = liveInputFromUI(move(40000, -40000, -1, true), 99)
	if !ok || item.event.P1 != 32767 || item.event.P2 != -32767 {
		t.Fatalf("unclamped relative move = %+v ok=%t", item.event, ok)
	}

	if _, ok := liveInputFromUI(move(0, 0, -1, true), 99); ok {
		t.Fatal("zero relative motion was forwarded")
	}
	if _, ok := liveInputFromUI(move(4, 4, -1, false), 99); ok {
		t.Fatal("hover motion outside the canvas was forwarded")
	}
	if _, ok := liveInputFromUI(move(4, 4, 0, false), 99); !ok {
		t.Fatal("dragging outside the canvas stopped forwarding motion")
	}

	down := desktopui.SessionInput{
		Event:  ui.InputEvent{Kind: ui.InputPointerDown, Pointer: ui.PointerMouse, Button: 0},
		Rel:    true,
		Inside: true,
	}
	item, ok = liveInputFromUI(down, 99)
	if !ok || item.event != (proto.InputEvent{Type: proto.InMouseBtn, P1: 1, P2: 1}) {
		t.Fatalf("relative click = %+v ok=%t", item.event, ok)
	}
	if item.position.Type != 0 {
		t.Fatalf("relative click teleported the peer cursor: %+v", item.position)
	}
}

func TestLiveInputQueueAddsRelativeMotion(t *testing.T) {
	q := newLiveInputQueue(99)
	move := func(dx, dy int32) desktopui.SessionInput {
		return desktopui.SessionInput{
			Event:  ui.InputEvent{Kind: desktopui.InputPointerMove, Pointer: ui.PointerMouse, Button: -1},
			Rel:    true,
			DX:     dx,
			DY:     dy,
			Inside: true,
		}
	}
	for _, d := range [][2]int32{{5, -3}, {2, 1}, {30000, 0}} {
		if !q.handle(move(d[0], d[1])) {
			t.Fatalf("relative motion %v not queued", d)
		}
	}
	if q.count != 1 {
		t.Fatalf("queued %d items, want the deltas merged into one", q.count)
	}
	if got := q.items[0].event; got.Type != proto.InMouseRel || got.P1 != 30007 || got.P2 != -2 {
		t.Fatalf("merged motion = %+v, want InMouseRel 30007,-2", got)
	}
	// Two more 20000 deltas must survive without saturating or wrapping.
	for i := 0; i < 2; i++ {
		if !q.handle(move(20000, 0)) {
			t.Fatal("large motion not queued")
		}
	}
	if q.count != 3 || q.items[0].event.P1 != 30007 || q.items[1].event.P1 != 20000 || q.items[2].event.P1 != 20000 {
		t.Fatalf("dropped part of a turn: %+v", q.items[:q.count])
	}

	if !q.handle(desktopui.SessionInput{Event: ui.InputEvent{Kind: ui.InputPointerDown, Pointer: ui.PointerMouse, Button: 0}, Inside: true, X: 10, Y: 20}) {
		t.Fatal("click after motion not queued")
	}
	if q.count != 4 || q.items[3].event.Type != proto.InMouseBtn {
		t.Fatalf("click did not land behind the merged motion: count=%d", q.count)
	}
	if q.items[3].position.Type != proto.InMouseAbs || q.items[3].position.P1 != 10 {
		t.Fatalf("absolute click lost its position: %+v", q.items[3].position)
	}
}
