package main

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"opengv/internal/desktopui"
	"opengv/internal/proto"
)

func TestLiveInputPhysicalKeys(t *testing.T) {
	for _, tt := range []struct {
		code          ui.KeyCode
		vk, scan, ext int32
	}{
		{ui.CodeKeyA, 'A', 0x1e, 0}, {ui.CodeKeyZ, 'Z', 0x2c, 0},
		{ui.CodeDigit0, '0', 0x0b, 0}, {ui.CodeF12, 0x7b, 0x58, 0},
		{ui.CodeNumpad0, 0x60, 0x52, 0},
		{ui.CodeEnter, 0x0d, 0x1c, 0}, {ui.CodeNumpadEnter, 0x0d, 0x1c, 1},
		{ui.CodeControlLeft, 0xa2, 0x1d, 0}, {ui.CodeControlRight, 0xa3, 0x1d, 1},
	} {
		for _, kind := range []ui.InputKind{ui.InputKeyDown, ui.InputKeyUp} {
			got, ok := liveWindowsKey(ui.InputEvent{Kind: kind, Code: tt.code, Key: ui.KeyX})
			want := proto.InputEvent{Type: proto.InKey, P1: tt.vk, P2: tt.scan, P3: liveInputBit(kind == ui.InputKeyDown), P4: tt.ext}
			if !ok || got != want {
				t.Fatalf("code %v, kind %v: got %+v, want %+v", tt.code, kind, got, want)
			}
		}
	}
	if _, ok := liveWindowsKey(ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyA}); ok {
		t.Fatal("a logical key without a physical position was forwarded")
	}
}

func TestLiveInputOrdersEventsAndReleasesBeforeDisplay(t *testing.T) {
	client, server := net.Pipe()
	defer server.Close()
	if err := server.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	q := newLiveInputQueue(99)
	link := &liveLink{ctrl: client}
	defer func() { cancel(); _ = client.Close(); <-q.done }()

	put := func(e ui.InputEvent, x, y int32) {
		t.Helper()
		if !q.handle(desktopui.SessionInput{Event: e, X: x, Y: y, Inside: true}) {
			t.Fatalf("event not queued: %+v", e)
		}
	}
	at := func(x, y int32) proto.InputEvent { return proto.InputEvent{Type: proto.InMouseAbs, P1: x, P2: y} }
	mouse := func(kind ui.InputKind, button int) ui.InputEvent {
		return ui.InputEvent{Kind: kind, Button: button, Pointer: ui.PointerMouse}
	}
	put(mouse(desktopui.InputPointerMove, -1), 1, 2)
	put(mouse(desktopui.InputPointerMove, -1), 3, 4)
	put(mouse(ui.InputPointerDown, 0), 5, 6)
	if !q.handle(desktopui.SessionInput{Event: ui.InputEvent{Kind: desktopui.InputScroll}, ScrollDY: -99, X: 7, Y: 8, Inside: true}) {
		t.Fatal("wheel not queued")
	}
	put(ui.InputEvent{Kind: ui.InputKeyDown, Code: ui.CodeKeyA, Repeat: true}, 0, 0) // not held yet
	put(ui.InputEvent{Kind: ui.InputKeyDown, Code: ui.CodeKeyA}, 0, 0)

	result := make(chan error, 1)
	go func() { result <- q.run(ctx, link) }()
	readEvent := func(want proto.InputEvent) {
		t.Helper()
		typ, err := proto.ReadType(server)
		if err != nil || typ != proto.CtrlInputEvent {
			t.Fatalf("input header = %v, %v", typ, err)
		}
		b, err := proto.ReadN(server, 20)
		if err != nil {
			t.Fatal(err)
		}
		got, err := proto.ParseInputEvent(b)
		if err != nil || got != want {
			t.Fatalf("input packet = %+v, %v; want %+v", got, err, want)
		}
	}
	readEvent(at(3, 4))
	readEvent(at(5, 6))
	readEvent(proto.InputEvent{Type: proto.InMouseBtn, P1: 1, P2: 1})
	readEvent(at(7, 8))
	readEvent(proto.InputEvent{Type: proto.InMouseWheel, P1: 120})
	readEvent(proto.InputEvent{Type: proto.InKey, P1: 'A', P2: 0x1e, P3: 1})

	display := proto.DisplaySwitchRequest{ID: 1, Index: 1}
	switched := make(chan error, 1)
	go func() {
		err := q.beforeDisplay(ctx)
		if err == nil {
			err = link.send(proto.CtrlDisplaySwitch, display.Marshal())
		}
		switched <- err
	}()
	readEvent(proto.InputEvent{Type: proto.InMouseBtn, P1: 1})
	readEvent(proto.InputEvent{Type: proto.InKey, P1: 'A', P2: 0x1e})
	typ, err := proto.ReadType(server)
	if err != nil || typ != proto.CtrlDisplaySwitch {
		t.Fatalf("display request = %v, %v", typ, err)
	}
	b, err := proto.ReadN(server, proto.DisplaySwitchRequestSize)
	if err != nil {
		t.Fatal(err)
	}
	got, err := proto.ParseDisplaySwitchRequest(b)
	if err != nil || got != display {
		t.Fatalf("display packet = %+v, %v", got, err)
	}
	if err := <-switched; err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := <-result; err != nil {
		t.Fatal(err)
	}
}

func TestLiveInputFailsClosedOnDiscreteOverflowOrWatch(t *testing.T) {
	q := newLiveInputQueue(99)
	key := desktopui.SessionInput{Event: ui.InputEvent{Kind: ui.InputKeyDown, Code: ui.CodeKeyA}}
	for range liveInputLimit {
		q.handle(key)
	}
	repeat := key
	repeat.Event.Repeat = true
	q.handle(repeat)
	if q.overflow || q.count != liveInputLimit {
		t.Fatal("repeat overflow changed the reliable input queue")
	}
	key.Event.Kind = ui.InputKeyUp
	q.handle(key)
	if err := q.run(context.Background(), &liveLink{}); err == nil {
		t.Fatal("queue saturation did not stop the session")
	}
	if q.handle(key) {
		t.Fatal("closed queue still accepted input")
	}
	q = newLiveInputQueue(99)
	q.handle(key)
	if err := q.run(context.Background(), &liveLink{watchOnly: true}); err == nil {
		t.Fatal("watch session started an input writer")
	}
}
