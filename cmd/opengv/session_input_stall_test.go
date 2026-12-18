package main

import (
	"context"
	"runtime"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/egoist/mygo/ui"

	"opengv/internal/desktopui"
	"opengv/internal/keymap"
	"opengv/internal/proto"
)

func stallKey(kind ui.InputKind, code ui.KeyCode) desktopui.SessionInput {
	return desktopui.SessionInput{Event: ui.InputEvent{Kind: kind, Code: code}}
}

func stallWheel(x int32, dy float32) desktopui.SessionInput {
	return desktopui.SessionInput{Inside: true, X: x, ScrollDY: dy, Event: ui.InputEvent{Kind: desktopui.InputScroll}}
}

func startStallQueue(t *testing.T, q *liveInputQueue, link *liveLink) {
	ctx, cancel := context.WithCancel(t.Context())
	link.desktopCtx = ctx
	done := make(chan error, 1)
	go func() { done <- q.run(ctx, link) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
}

func TestLiveInputStallWheelReserve(t *testing.T) {
	q := newLiveInputQueue(24)
	q.head = len(q.items) - 3 // exercise both sides of the ring
	button := desktopui.SessionInput{Inside: true, Rel: true, Event: ui.InputEvent{Kind: ui.InputPointerDown, Pointer: ui.PointerMouse}}
	q.handle(stallKey(ui.InputKeyDown, ui.CodeControlLeft))
	q.handle(button)
	for i := range 2048 {
		q.handle(stallWheel(int32(i), -24)) // different targets cannot be merged
	}
	if q.overflow || q.count != liveInputLimit-liveInputReserve {
		t.Fatalf("wheel burst consumed release reserve: count=%d overflow=%t", q.count, q.overflow)
	}
	button.Event.Kind = ui.InputPointerUp
	q.handle(button)
	q.handle(stallKey(ui.InputKeyUp, ui.CodeControlLeft))
	last := (q.head + q.count - 1) % len(q.items)
	if q.overflow || q.items[last].event != (proto.InputEvent{Type: proto.InKey, P1: 0xa2, P2: 0x1d}) ||
		q.items[(last+len(q.items)-1)%len(q.items)].event != (proto.InputEvent{Type: proto.InMouseBtn, P1: 1}) {
		t.Fatal("scrolling lost the button or Ctrl release")
	}
}

func TestLiveInputStallWheelBoundaries(t *testing.T) {
	q := newLiveInputQueue(24)
	q.head = len(q.items) - 1
	for range 2048 {
		q.handle(stallWheel(7, -24))
	}
	var sum int32
	for i := range q.count {
		item := q.items[(q.head+i)%len(q.items)]
		if item.position != (proto.InputEvent{Type: proto.InMouseAbs, P1: 7}) || item.event.Type != proto.InMouseWheel || item.event.P1 <= 0 || item.event.P1 > 1200 {
			t.Fatalf("invalid wheel item %+v", item)
		}
		sum += item.event.P1
	}
	if q.overflow || sum != 2048*120 {
		t.Fatalf("same-target burst: delta=%d overflow=%t", sum, q.overflow)
	}

	// Reversals, target changes, modifier edges and relative mode delimit bursts.
	n := q.count
	q.handle(stallWheel(7, 24))
	q.handle(stallWheel(8, 24))
	q.handle(stallKey(ui.InputKeyDown, ui.CodeControlLeft))
	q.handle(stallWheel(8, 24))
	rel := stallWheel(8, 24)
	rel.Rel = true
	q.handle(rel)
	if q.count != n+5 || q.items[(q.head+n+4)%len(q.items)].position.Type != 0 {
		t.Fatal("wheel merged across a direction, position, key or mode change")
	}
}

func TestLiveInputMappedDigitMatchesPhysicalKey(t *testing.T) {
	q := newLiveInputQueue(24)
	for i, digit := range "1234567890" {
		table, err := keymap.Parse([]string{"W=" + string(digit)})
		if err != nil {
			t.Fatal(err)
		}
		q.setKeymap(table)
		for _, kind := range []ui.InputKind{ui.InputKeyDown, ui.InputKeyUp} {
			q.handle(stallKey(kind, ui.CodeKeyW))
			want, ok := liveWindowsKey(ui.InputEvent{Kind: kind, Code: ui.CodeDigit1 + ui.KeyCode(i)})
			if got := q.items[q.count-1].event; !ok || got != want {
				t.Errorf("W=%c: got %+v, want %+v", digit, got, want)
			}
		}
	}
}

func TestLiveInputStallSharedModifier(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := newLiveInputQueue(24)
		table, err := keymap.Parse([]string{"CapsLock=LeftCtrl"})
		if err != nil {
			t.Fatal(err)
		}
		q.setKeymap(table)
		q.handle(stallKey(ui.InputKeyDown, ui.CodeControlLeft))
		q.handle(stallKey(ui.InputKeyDown, ui.CodeCapsLock))
		q.setKeymap(keymap.Table{})
		q.handle(stallKey(ui.InputKeyUp, ui.CodeControlLeft))
		q.handle(stallKey(ui.InputKeyDown, ui.CodeShiftRight))
		q.handle(stallKey(ui.InputKeyDown, ui.CodeKeyV))
		q.handle(stallKey(ui.InputKeyUp, ui.CodeKeyV))
		q.handle(stallKey(ui.InputKeyUp, ui.CodeShiftRight))
		q.handle(stallKey(ui.InputKeyUp, ui.CodeCapsLock))

		wire := &pressureInputWriter{}
		link := &liveLink{desktop: wire, clipPastes: make(chan clipboardPaste)}
		startStallQueue(t, q, link)
		synctest.Wait()
		select {
		case request := <-link.clipPastes:
			request.done <- nil
		default:
			t.Error("lost Ctrl+Shift+V while remapped CapsLock still held Ctrl")
		}
		synctest.Wait()
		want := []proto.InputEvent{
			{Type: proto.InKey, P1: 0xa2, P2: 0x1d, P3: 1},
			{Type: proto.InKey, P1: 0xa1, P2: 0x36, P3: 1},
			{Type: proto.InKey, P1: 'V', P2: 0x2f, P3: 1},
			{Type: proto.InKey, P1: 'V', P2: 0x2f},
			{Type: proto.InKey, P1: 0xa1, P2: 0x36},
			{Type: proto.InKey, P1: 0xa2, P2: 0x1d},
		}
		if !slices.Equal(wire.sent, want) {
			t.Fatalf("shared modifier sent %+v, want %+v", wire.sent, want)
		}
	})
}

func TestLiveInputStallResetDuringPaste(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := newLiveInputQueue(24)
		wire := &pressureInputWriter{}
		link := &liveLink{desktop: wire, clipPastes: make(chan clipboardPaste)}
		q.handle(stallKey(ui.InputKeyDown, ui.CodeControlLeft))
		q.handle(stallKey(ui.InputKeyDown, ui.CodeKeyV))
		startStallQueue(t, q, link)
		request := <-link.clipPastes // no clipboard reader or OS clipboard involved
		ack := q.requestReset()
		request.done <- nil
		<-ack
		want := []proto.InputEvent{
			{Type: proto.InKey, P1: 0xa2, P2: 0x1d, P3: 1},
			{Type: proto.InKey, P1: 0xa2, P2: 0x1d},
		}
		if !slices.Equal(wire.sent, want) {
			t.Fatalf("stale paste after reset: %+v", wire.sent)
		}
	})
}

func TestLiveInputStallResetBeforeWrite(t *testing.T) {
	q := newLiveInputQueue(24)
	wire := &pressureInputWriter{}
	link := &liveLink{desktop: wire}
	link.writeMu.Lock() // a different control write owns the transport
	q.handle(desktopui.SessionInput{Inside: true, X: 7, Event: ui.InputEvent{Kind: ui.InputPointerDown, Pointer: ui.PointerMouse}})
	startStallQueue(t, q, link)
	deadline := time.Now().Add(2 * time.Second)
	for {
		q.mu.Lock()
		dequeued := q.count == 0
		q.mu.Unlock()
		if dequeued {
			break
		}
		if time.Now().After(deadline) {
			link.writeMu.Unlock()
			t.Fatal("input was never dequeued")
		}
		runtime.Gosched()
	}
	ack := q.requestReset()
	link.writeMu.Unlock()
	select {
	case <-ack:
	case <-q.done:
		t.Fatal("writer stopped before reset")
	case <-time.After(2 * time.Second):
		t.Fatal("writer did not acknowledge reset")
	}
	if len(wire.sent) != 0 {
		t.Fatalf("unsent click survived reset: %+v", wire.sent)
	}
}

func TestLiveInputStallResetDuringPosition(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := newLiveInputQueue(24)
		wire := &pressureInputWriter{blocked: true}
		q.handle(desktopui.SessionInput{Inside: true, X: 7, Event: ui.InputEvent{Kind: ui.InputPointerDown, Pointer: ui.PointerMouse}})
		startStallQueue(t, q, &liveLink{desktop: wire})
		synctest.Wait() // position write has started, button is the rest of this item
		q.handle(stallWheel(8, -24))
		ack := q.requestReset()
		q.handle(latencyMove(true, 1))
		<-ack
		synctest.Wait()
		want := []proto.InputEvent{
			{Type: proto.InMouseAbs, P1: 7},
			{Type: proto.InMouseBtn, P1: 1, P2: 1},
			{Type: proto.InMouseBtn, P1: 1},
			{Type: proto.InMouseRel, P1: 1},
		}
		if !slices.Equal(wire.sent, want) {
			t.Fatalf("reset split a click or replayed stale scrolling: %+v", wire.sent)
		}
	})
}

func TestLiveInputStallResetDuringWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := newLiveInputQueue(24)
		table, err := keymap.Parse([]string{"CapsLock=LeftCtrl"})
		if err != nil {
			t.Fatal(err)
		}
		q.setKeymap(table)
		wire := &pressureInputWriter{blocked: true}
		q.handle(stallKey(ui.InputKeyDown, ui.CodeControlLeft))
		startStallQueue(t, q, &liveLink{desktop: wire})
		synctest.Wait() // Ctrl down is already on the wire
		q.handle(stallKey(ui.InputKeyDown, ui.CodeKeyA))
		ack := q.requestReset()
		q.handle(stallKey(ui.InputKeyDown, ui.CodeCapsLock))
		stale := stallKey(ui.InputKeyDown, ui.CodeControlLeft)
		stale.Event.Repeat = true
		q.handle(stale)
		q.handle(stallKey(ui.InputKeyUp, ui.CodeControlLeft))
		q.handle(stallKey(ui.InputKeyDown, ui.CodeKeyB))
		q.handle(stallKey(ui.InputKeyUp, ui.CodeKeyB))
		q.handle(stallKey(ui.InputKeyUp, ui.CodeCapsLock))
		<-ack
		synctest.Wait()
		ctrl := proto.InputEvent{Type: proto.InKey, P1: 0xa2, P2: 0x1d, P3: 1}
		up := ctrl
		up.P3 = 0
		want := []proto.InputEvent{ctrl, up, ctrl,
			{Type: proto.InKey, P1: 'B', P2: 0x30, P3: 1},
			{Type: proto.InKey, P1: 'B', P2: 0x30}, up}
		if !slices.Equal(wire.sent, want) {
			t.Fatalf("late physical edges affected rearmed chord: %+v", wire.sent)
		}
	})
}
