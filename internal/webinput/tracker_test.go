package webinput_test

import (
	"errors"
	"slices"
	"sync"
	"testing"

	"opengv/internal/proto"
	"opengv/internal/webinput"
)

type logEvents []proto.InputEvent

func (events *logEvents) send(e proto.InputEvent) error {
	*events = append(*events, e)
	return nil
}

func (events *logEvents) check(t *testing.T, want ...proto.InputEvent) {
	t.Helper()
	if !slices.Equal(*events, want) {
		t.Fatalf("events: %+v\nwant:   %+v", *events, want)
	}
	*events = nil
}

func apply(t *testing.T, tr *webinput.Tracker, events *logEvents, ms ...webinput.Message) {
	t.Helper()
	for _, m := range ms {
		if err := tr.Apply(m, events.send); err != nil {
			t.Fatalf("apply %+v: %v", m, err)
		}
	}
}

func abs(x, y int32) proto.InputEvent {
	return proto.InputEvent{Type: proto.InMouseAbs, P1: x, P2: y}
}

func btn(n, down int32) proto.InputEvent {
	return proto.InputEvent{Type: proto.InMouseBtn, P1: n, P2: down}
}

func winKey(vk, scan, down, e0 int32) proto.InputEvent {
	return proto.InputEvent{Type: proto.InKey, P1: vk, P2: scan, P3: down, P4: e0}
}

func TestPointersBecomeOrderedNativeEvents(t *testing.T) {
	var tr webinput.Tracker
	var got logEvents
	apply(t, &tr, &got, move(0, 65535), move(65535, 0))
	got.check(t, abs(0, 65535), abs(65535, 0))
	for name, id := range map[string]int32{"left": 1, "right": 2, "middle": 3} {
		apply(t, &tr, &got, button(name, true, 40, 50), button(name, true, 35, 40), button(name, false, 0, 1), button(name, false, 11, 12))
		got.check(t, abs(40, 50), btn(id, 1), abs(0, 1), btn(id, 0))
	}
	for _, delta := range []int{-360, -240, -120, 120, 240, 360} {
		apply(t, &tr, &got, wheel(delta, 1024, 65535))
		got.check(t, abs(1024, 65535), proto.InputEvent{Type: proto.InMouseWheel, P1: int32(delta)})
	}
	apply(t, &tr, &got, reset())
	got.check(t)
}

func TestPhysicalPositions(t *testing.T) {
	table := []struct {
		code         string
		vk, scan, e0 int32
	}{
		{"KeyA", 'A', 0x1e, 0}, {"KeyB", 'B', 0x30, 0}, {"KeyZ", 'Z', 0x2c, 0},
		{"Digit1", '1', 0x02, 0}, {"Digit9", '9', 0x0a, 0}, {"Digit0", '0', 0x0b, 0},
		{"F1", 0x70, 0x3b, 0}, {"F10", 0x79, 0x44, 0}, {"F11", 0x7a, 0x57, 0}, {"F12", 0x7b, 0x58, 0},
		{"Numpad0", 0x60, 0x52, 0}, {"Numpad2", 0x62, 0x50, 0}, {"NumpadEnter", 0x0d, 0x1c, 1}, {"Enter", 0x0d, 0x1c, 0},
		{"ArrowDown", 0x28, 0x50, 1}, {"Delete", 0x2e, 0x53, 1}, {"NumpadDecimal", 0x6e, 0x53, 0},
		{"Escape", 0x1b, 0x01, 0}, {"Tab", 0x09, 0x0f, 0}, {"IntlBackslash", 0xe2, 0x56, 0},
		{"MetaLeft", 0x5b, 0x5b, 1}, {"MetaRight", 0x5c, 0x5c, 1}, {"ContextMenu", 0x5d, 0x5d, 1},
		{"ControlLeft", 0xa2, 0x1d, 0}, {"ControlRight", 0xa3, 0x1d, 1},
		{"ShiftLeft", 0xa0, 0x2a, 0}, {"ShiftRight", 0xa1, 0x36, 0}, {"AltRight", 0xa5, 0x38, 1},
		{"PrintScreen", 0x2c, 0, 0}, {"Pause", 0x13, 0, 0},
	}
	for _, tc := range table {
		t.Run(tc.code, func(t *testing.T) {
			var tr webinput.Tracker
			var got logEvents
			apply(t, &tr, &got, key(tc.code, false), key(tc.code, true), key(tc.code, true), key(tc.code, false), key(tc.code, false))
			got.check(t, winKey(tc.vk, tc.scan, 1, tc.e0), winKey(tc.vk, tc.scan, 0, tc.e0))
		})
	}
}

func TestInvalidConstructedMessageEmitsNothing(t *testing.T) {
	var tr webinput.Tracker
	var got logEvents
	apply(t, &tr, &got, key("KeyA", true))
	got.check(t, winKey('A', 0x1e, 1, 0))
	maxInt := int(^uint(0) >> 1)
	bad := []webinput.Message{
		{}, {Type: "connect", Kind: "reset"}, {Type: "input-mode", Kind: "reset"}, {Type: "input", Kind: "sas"},
		{Type: "input", Kind: "move", X: ptr(0)}, {Type: "input", Kind: "move", Y: ptr(0)},
		{Type: "input", Kind: "key", Code: "KeyA"}, {Type: "input", Kind: "key", Code: "KeyA", Down: ptr(false), Delta: ptr(0)},
		{Type: "input", Kind: "button", Button: "left", Down: ptr(false), X: ptr(0)}, {Type: "input", Kind: "reset", Down: ptr(false)},
		move(-1, 65535), move(65536, 0), move(maxInt, 0), move(10, -1), move(10, 65536),
		wheel(120, 0, 65536), button("left", true, -1, 0), button("LEFT", false, 0, 0), button("back", true, 0, 0),
	}
	for _, delta := range []int{-480, -361, -119, 0, 1, 119, 121, 361, 480, maxInt, -maxInt - 1} {
		bad = append(bad, wheel(delta, 10, 10))
	}
	for _, code := range []string{"", "KeyAA", "Keya", "keyA", " KeyA", "KeyA ", "Digit00", "F0", "F13", "Numpad10", "65", "SuperLeft", "OSLeft", "Control", "Ctrl+Alt+Delete", "AudioVolumeMute", "Power", "Unidentified"} {
		bad = append(bad, key(code, true))
	}
	for _, m := range bad {
		if err := tr.Apply(m, got.send); err == nil {
			t.Errorf("accepted malformed struct: %+v", m)
		}
		got.check(t)
	}
	if tr.Apply(key("KeyA", false), nil) == nil || tr.Reset(nil) == nil {
		t.Fatal("nil sender was accepted")
	}
	apply(t, &tr, &got, reset())
	got.check(t, winKey('A', 0x1e, 0, 0))
}

func TestOrderedReleaseAndSessionIsolation(t *testing.T) {
	var first, second webinput.Tracker
	var got logEvents
	apply(t, &first, &got, key("ControlRight", true), button("left", true, 11, 22), key("KeyA", true), key("KeyB", true), key("KeyA", false), button("left", false, 33, 44), button("left", true, 55, 66))
	got.check(t, winKey(0xa3, 0x1d, 1, 1), abs(11, 22), btn(1, 1), winKey('A', 0x1e, 1, 0), winKey('B', 0x30, 1, 0), winKey('A', 0x1e, 0, 0), abs(33, 44), btn(1, 0), abs(55, 66), btn(1, 1))
	apply(t, &second, &got, key("KeyB", false), key("KeyA", true))
	got.check(t, winKey('A', 0x1e, 1, 0))
	if err := first.Reset(got.send); err != nil {
		t.Fatal(err)
	}
	got.check(t, btn(1, 0), winKey('B', 0x30, 0, 0), winKey(0xa3, 0x1d, 0, 1))
	apply(t, &first, &got, reset(), key("KeyB", false), button("left", false, 0, 0))
	got.check(t)
	apply(t, &second, &got, reset(), reset())
	got.check(t, winKey('A', 0x1e, 0, 0))
}

func TestWriteFailureDoesNotInventOrForgetEdges(t *testing.T) {
	fault := errors.New("synthetic write failure")
	for _, failAt := range []int{1, 2} { // position vs button-down write
		var tr webinput.Tracker
		var calls logEvents
		err := tr.Apply(button("right", true, 7, 8), func(e proto.InputEvent) error {
			_ = calls.send(e)
			if len(calls) == failAt {
				return fault
			}
			return nil
		})
		if !errors.Is(err, fault) || len(calls) != failAt {
			t.Fatalf("failAt=%d: %v, %+v", failAt, err, calls)
		}
		calls = nil
		apply(t, &tr, &calls, reset())
		calls.check(t)
	}
	var tr webinput.Tracker
	var calls logEvents
	apply(t, &tr, &calls, key("KeyA", true), key("KeyB", true), key("KeyZ", true))
	calls = nil
	if err := tr.Apply(key("KeyB", false), func(proto.InputEvent) error { return fault }); !errors.Is(err, fault) {
		t.Fatalf("failed up not returned: %v", err)
	}
	err := tr.Reset(func(e proto.InputEvent) error {
		_ = calls.send(e)
		if len(calls) == 2 {
			return fault
		}
		return nil
	})
	if !errors.Is(err, fault) {
		t.Fatalf("failed Reset returned %v", err)
	}
	calls.check(t, winKey('Z', 0x2c, 0, 0), winKey('B', 0x30, 0, 0))
	// A real transport closes on write error. This artificial sender can
	// recover, letting us inspect which edges remained without any OS input.
	apply(t, &tr, &calls, reset(), reset())
	calls.check(t, winKey('B', 0x30, 0, 0), winKey('A', 0x1e, 0, 0))
}

func TestConcurrentWritersCannotSeparatePointerAndAction(t *testing.T) {
	var tr webinput.Tracker
	var events logEvents
	var lock sync.Mutex
	send := func(e proto.InputEvent) error {
		lock.Lock()
		defer lock.Unlock()
		return events.send(e)
	}
	const writers = 50
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			delta := ((i % 3) + 1) * 120
			if err := tr.Apply(wheel(delta, i, i), send); err != nil {
				t.Error(err)
			}
			if err := tr.Apply(key("Enter", true), send); err != nil {
				t.Error(err)
			}
		}()
	}
	close(start)
	wg.Wait()
	if err := tr.Reset(send); err != nil {
		t.Fatal(err)
	}
	if len(events) != 2*writers+2 || events[len(events)-1] != winKey(0x0d, 0x1c, 0, 0) {
		t.Fatalf("lost/interleaved key edge, events: %+v", events)
	}
	keyDowns := 0
	for i := 0; i < len(events)-1; i++ {
		e := events[i]
		if e == winKey(0x0d, 0x1c, 1, 0) {
			keyDowns++
			continue
		}
		i++
		if i >= len(events)-1 || e.Type != proto.InMouseAbs || events[i] != (proto.InputEvent{Type: proto.InMouseWheel, P1: ((e.P1 % 3) + 1) * 120}) {
			t.Fatalf("pointer/action pair split: %+v", events)
		}
	}
	if keyDowns != 1 {
		t.Fatalf("sent %d Enter downs", keyDowns)
	}
}
