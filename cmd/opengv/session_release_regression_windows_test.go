package main

import (
	"context"
	"fmt"
	"image"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"opengv/internal/desktopui"
	"opengv/internal/keymap"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

// Record what the input writer actually sent, not just what the canvas queued.
type sessionReleaseWire struct {
	nat.DesktopLink
	q       *liveInputQueue
	keys    []proto.InputEvent
	flushed chan []proto.InputEvent
}

func (w *sessionReleaseWire) WriteControl(_ context.Context, typ uint32, body []byte) error {
	if typ != proto.CtrlInputEvent {
		return fmt.Errorf("unexpected control message %d", typ)
	}
	ev, err := proto.ParseInputEvent(body)
	if err != nil {
		return err
	}
	switch ev.Type {
	case proto.InKey:
		w.keys = append(w.keys, ev)
	case proto.InMouseRel:
		w.flushed <- w.keys
		w.keys = nil
	}
	return nil
}

// Only this marker generates relative motion. It follows pending resets and
// key edges without itself clearing any keys or relying on a sleep.
func (w *sessionReleaseWire) drain(t *testing.T) []proto.InputEvent {
	t.Helper()
	marker := desktopui.SessionInput{
		Event:  ui.InputEvent{Kind: desktopui.InputPointerMove, Pointer: ui.PointerMouse, Button: -1},
		Inside: true, Rel: true, DX: 1,
	}
	if !w.q.handle(marker) {
		t.Fatal("input queue rejected marker")
	}
	select {
	case keys := <-w.flushed:
		return keys
	case <-time.After(3 * time.Second):
		t.Fatal("input writer did not reach marker")
		return nil
	}
}

func (w *sessionReleaseWire) expect(t *testing.T, want ...proto.InputEvent) {
	t.Helper()
	if got := w.drain(t); !slices.Equal(got, want) {
		t.Fatalf("sent keys %+v, want %+v", got, want)
	}
}

func newReleaseSession(t *testing.T) (*desktopui.Session, *sessionReleaseWire) {
	t.Helper()
	q := newLiveInputQueue(24)
	table, err := keymap.Parse([]string{"W=Up", "CapsLock=LeftCtrl"})
	if err != nil {
		t.Fatal(err)
	}
	q.setKeymap(table)
	wire := &sessionReleaseWire{q: q, flushed: make(chan []proto.InputEvent, 1)}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- q.run(ctx, &liveLink{desktop: wire, desktopCtx: ctx}) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	return &desktopui.Session{
		Frame: ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 32, 32))), FrameWidth: 32, FrameHeight: 32,
		OnInput: q.handle, OnInputReset: q.reset,
	}, wire
}

func TestSessionReleaseRegressionTransitions(t *testing.T) {
	for _, transition := range []string{"blur", "control-center", "enter-fullscreen", "leave-fullscreen", "disconnect", "ended"} {
		t.Run(transition, func(t *testing.T) {
			s, wire := newReleaseSession(t)
			resets := 0
			s.OnInputReset = func() { resets++; wire.q.reset() }
			full := transition == "leave-fullscreen"
			s.IsFullscreen = func() bool { return full }
			s.OnFullscreen = func() { full = !full }
			s.OnDisconnect = func() {
				if resets != 1 {
					t.Fatal("disconnect ran before releasing input")
				}
				s.Ended = true
			}
			w := newControllerWindow(t, s.View, 960, 640)
			w.SetFocused(true)
			w.ClickAt(ui.Point{X: 480, Y: 340})
			w.CodeDown(0, ui.CodeKeyW)
			w.CodeDown(ui.Ctrl, ui.CodeControlLeft)
			up := proto.InputEvent{Type: proto.InKey, P1: 0x26, P2: 0x48, P3: 1, P4: 1}
			ctrl := proto.InputEvent{Type: proto.InKey, P1: 0xa2, P2: 0x1d, P3: 1}
			wire.expect(t, up, ctrl) // A reset must not just discard unsent presses.

			switch transition {
			case "blur":
				w.SetFocused(false)
			case "control-center":
				if err := w.Click("控制中心"); err != nil {
					t.Fatal(err)
				}
				if !slices.ContainsFunc(w.AccessAll(), func(a ui.AccessInfo) bool { return a.Role == ui.RoleMenu }) {
					t.Fatal("control center did not open")
				}
			case "enter-fullscreen", "leave-fullscreen":
				w.Key(ui.Ctrl|ui.Alt, ui.KeyF)
				if full != (transition == "enter-fullscreen") {
					t.Fatal("fullscreen shortcut did not toggle")
				}
			case "disconnect":
				w.Key(ui.Ctrl, ui.KeyQ)
				if !s.Ended {
					t.Fatal("disconnect shortcut did not run")
				}
			case "ended":
				s.Ended = true // retain the last frame
				w.publish()
			}
			up.P3, ctrl.P3 = 0, 0
			// Releases come from a map, in either order.
			if got := wire.drain(t); resets != 1 || len(got) != 2 || !slices.Contains(got, up) || !slices.Contains(got, ctrl) {
				t.Fatalf("expected one reset and one release per sent key, got %d resets and %+v", resets, got)
			}
			if transition == "control-center" {
				w.Key(0, ui.KeyEscape)
			}
			w.SetFocused(true)
			w.CodeDown(0, ui.CodeKeyB)
			w.CodeUp(0, ui.CodeKeyB)
			wire.expect(t) // restoring focus must not rearm the picture

			w.ClickAt(ui.Point{X: 480, Y: 340})
			w.CodeDown(ui.Ctrl, ui.CodeCapsLock)
			if s.Ended {
				wire.expect(t)
				return
			}
			ctrl.P3 = 1
			wire.expect(t, ctrl)
			// The old Ctrl is still physically down. Its late release
			// must not release the new Ctrl held by the remapped CapsLock.
			w.CodeUp(0, ui.CodeControlLeft)
			w.CodeUp(0, ui.CodeKeyW)
			wire.expect(t)
			w.CodeUp(0, ui.CodeCapsLock)
			ctrl.P3 = 0
			wire.expect(t, ctrl)
		})
	}
}

func TestSessionReleaseRegressionShiftEscape(t *testing.T) {
	s, wire := newReleaseSession(t)
	var tails []ui.InputEvent
	s.OnInput = func(in desktopui.SessionInput) bool {
		if in.Event.Kind == ui.InputKeyUp || in.Event.Repeat {
			tails = append(tails, in.Event)
		}
		return wire.q.handle(in)
	}
	captured := false
	s.OnCaptureMouse = func(on bool) bool { captured = on; return true }
	s.SetMouseScene(true, time.Now().Add(time.Minute))
	w := newControllerWindow(t, s.View, 960, 640)
	w.SetFocused(true)
	w.ClickAt(ui.Point{X: 480, Y: 340})
	w.CodeDown(ui.Shift, ui.CodeShiftLeft)
	shift := proto.InputEvent{Type: proto.InKey, P1: 0xa0, P2: 0x2a, P3: 1}
	wire.expect(t, shift)
	w.CodeDown(ui.Shift, ui.CodeEscape)
	shift.P3 = 0
	wire.expect(t, shift)
	if captured {
		t.Fatal("Shift+Esc did not release capture")
	}

	w.ClickAt(ui.Point{X: 480, Y: 340})
	w.CodeUp(0, ui.CodeShiftLeft)
	w.CodeUp(0, ui.CodeEscape)
	wire.expect(t)
	if len(tails) != 0 {
		t.Fatalf("local shortcut tail reached OnInput: %+v", tails)
	}
	if !captured {
		t.Fatal("picture click did not rearm capture")
	}
	w.CodeDown(0, ui.CodeEscape)
	w.CodeUp(0, ui.CodeEscape)
	wire.expect(t, proto.InputEvent{Type: proto.InKey, P1: 0x1b, P2: 1, P3: 1},
		proto.InputEvent{Type: proto.InKey, P1: 0x1b, P2: 1})
}

func TestSessionReleaseRegressionShortcutAndRepeat(t *testing.T) {
	// The headless tester supplies named keys without scan codes. Observe
	// OnInput before the Windows writer would discard those keys.
	s := &desktopui.Session{
		Frame: ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 32, 32))), FrameWidth: 32, FrameHeight: 32,
	}
	s.Shortcuts.Fullscreen = "F3"
	calls := 0
	s.OnFullscreen = func() { calls++ }
	var keys []ui.InputEvent
	s.OnInput = func(in desktopui.SessionInput) bool {
		if in.Event.Kind == ui.InputKeyDown || in.Event.Kind == ui.InputKeyUp {
			keys = append(keys, in.Event)
		}
		return true
	}
	w := newControllerWindow(t, s.View, 960, 640)
	w.SetFocused(true)
	w.ClickAt(ui.Point{X: 480, Y: 340})
	w.KeyPress(0, ui.KeyA)
	w.KeyPress(0, ui.KeyF3)
	w.ClickAt(ui.Point{X: 480, Y: 340})
	w.KeyRepeat(0, ui.KeyF3)
	w.KeyUp(0, ui.KeyF3)
	w.KeyRepeat(0, ui.KeyA)
	w.KeyUp(0, ui.KeyA)
	if calls != 1 || len(keys) != 1 || keys[0].Key != ui.KeyA || keys[0].Kind != ui.InputKeyDown {
		t.Fatalf("fullscreen calls=%d; forwarded keys across reset: %+v", calls, keys)
	}
	keys = nil
	w.KeyPress(0, ui.KeyA)
	w.KeyRepeat(0, ui.KeyA)
	w.KeyUp(0, ui.KeyA)
	if len(keys) != 3 || keys[0].Kind != ui.InputKeyDown || !keys[1].Repeat || keys[2].Kind != ui.InputKeyUp {
		t.Fatalf("fresh press/repeat/release after reset: %+v", keys)
	}
}
