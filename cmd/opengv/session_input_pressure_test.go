package main

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/egoist/mygo/ui"

	"opengv/internal/desktopui"
	"opengv/internal/keymap"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

type pressureInputWriter struct {
	nat.DesktopLink
	blocked bool
	sent    []proto.InputEvent
}

func (w *pressureInputWriter) WriteControl(ctx context.Context, typ uint32, body []byte) error {
	if typ != proto.CtrlInputEvent {
		return fmt.Errorf("unexpected message %d", typ)
	}
	event, err := proto.ParseInputEvent(body)
	if err != nil {
		return err
	}
	if w.blocked {
		w.blocked = false
		time.Sleep(600 * time.Millisecond)
	}
	w.sent = append(w.sent, event)
	return ctx.Err()
}

func TestLiveInputPressureOrderedRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := newLiveInputQueue(24)
		wire := &pressureInputWriter{}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- q.run(ctx, &liveLink{desktop: wire, desktopCtx: ctx}) }()
		// Multiple bursts force wrap-around in both the producer and consumer.
		for round := range 5 {
			var expected []proto.InputEvent
			wire.blocked = true
			wire.sent = nil
			for i := range 100 {
				for _, kind := range []ui.InputKind{ui.InputKeyDown, ui.InputKeyUp} {
					key := ui.InputEvent{Kind: kind, Code: ui.CodeKeyA + ui.KeyCode(i%26)}
					if !q.handle(desktopui.SessionInput{Event: key}) {
						t.Fatal("input rejected")
					}
					e, ok := liveWindowsKey(key)
					if !ok {
						t.Fatal("invalid fixture")
					}
					expected = append(expected, e)
					if i == 0 && kind == ui.InputKeyDown {
						synctest.Wait()
					}
				}
				for range 10 {
					q.handle(latencyMove(true, 2))
				}
				expected = append(expected, proto.InputEvent{Type: proto.InMouseRel, P1: 20})
			}
			synctest.Wait()
			q.mu.Lock()
			count, overflow := q.count, q.overflow
			q.mu.Unlock()
			if overflow || count != 299 {
				t.Fatalf("queue after stall=%d overflow=%t", count, overflow)
			}
			time.Sleep(600 * time.Millisecond)
			synctest.Wait()
			if !slices.Equal(wire.sent, expected) {
				t.Fatalf("burst %d: received %d of %d in wrong order", round, len(wire.sent), len(expected))
			}
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}

func TestLiveInputPressureReleaseReserve(t *testing.T) {
	q := newLiveInputQueue(24)
	key := desktopui.SessionInput{Event: ui.InputEvent{Kind: ui.InputKeyDown, Code: ui.CodeKeyW}}
	button := desktopui.SessionInput{Inside: true, Rel: true, Event: ui.InputEvent{Kind: ui.InputPointerDown, Pointer: ui.PointerMouse, Button: 0}}
	table, err := keymap.Parse([]string{"W=Up"})
	if err != nil {
		t.Fatal(err)
	}
	q.setKeymap(table)
	q.handle(key)
	q.handle(button)
	q.setKeymap(keymap.Table{})
	key.Event.Repeat = true
	for range 2048 {
		q.handle(key)
		q.handle(latencyMove(true, 7))
	}
	if q.count != liveInputLimit-liveInputReserve {
		t.Fatal("high-rate input consumed release reserve")
	}
	key.Event.Kind = ui.InputKeyUp // a stray repeat bit must not make a release droppable
	button.Event.Kind = ui.InputPointerUp
	q.handle(key)
	q.handle(button)
	release := q.items[0].event
	release.P3 = 0
	if q.overflow || release.P1 != 0x26 || q.items[2].event != q.items[0].event || q.items[q.count-2].event != release || q.items[q.count-1].event != (proto.InputEvent{Type: proto.InMouseBtn, P1: 1}) {
		t.Fatal("held key/button lost or remapped during backlog")
	}
	q.reset()
	key.Event.Repeat = false
	key.Event.Kind = ui.InputKeyDown
	q.handle(key)
	if q.items[0].event.P1 != 'W' {
		t.Fatal("previous mapping survived reset")
	}
}
