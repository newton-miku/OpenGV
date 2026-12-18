package host

import (
	"bytes"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"opengv/internal/media"
	"opengv/internal/proto"
)

type inputShutdownLog struct {
	mu       sync.Mutex
	events   []string
	released chan struct{}
}

func newShutdownSession(watchOnly bool) (*session, *inputShutdownLog) {
	log := &inputShutdownLog{released: make(chan struct{}, 1)}
	return &session{
		watchOnly: watchOnly,
		heldKey:   make(map[heldKeyID]heldKey),
		heldBtn:   make(map[int]bool),
		inputOps: &sessionInputOps{
			setRect: func(l, top, r, b int) { log.add(fmt.Sprintf("rect %d %d %d %d", l, top, r, b)) },
			clip: func(on bool, _, _, _, _ int) {
				log.add(fmt.Sprintf("clip %t", on))
			},
			key: func(vk, scan int, down, extended bool) {
				log.add(fmt.Sprintf("key %d %d %t %t", vk, scan, down, extended))
			},
			button: func(button int, down bool) {
				log.add(fmt.Sprintf("button %d %t", button, down))
				if !down {
					select {
					case log.released <- struct{}{}:
					default:
					}
				}
			},
		},
	}, log
}

func (l *inputShutdownLog) add(event string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, event)
}

func (l *inputShutdownLog) snapshot() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.events)
}

func pressShutdownInputs(s *session) {
	s.applyInput(proto.InputEvent{Type: proto.InKey, P1: 13, P2: 28, P3: 1, P4: 1})
	s.applyInput(proto.InputEvent{Type: proto.InMouseBtn, P1: 1, P2: 1})
}

func blockShutdownInput(t *testing.T, log *inputShutdownLog, want []string) {
	t.Helper()
	if got := log.snapshot(); !slices.Equal(got, want) {
		t.Fatalf("receiver input effects = %v; want %v", got, want)
	}
}

func TestReceiverInputReleasedBeforeMediaJoin(t *testing.T) {
	s, effects := newShutdownSession(false)
	original := media.Display{DeviceName: "original", X: -800, Width: 800, Height: 600}
	s.setActiveDisplay(0, original)
	s.setMouseRelative(true)
	pressShutdownInputs(s)
	want := []string{"rect -800 0 0 600", "clip true", "key 13 28 true true", "button 1 true", "clip false", "key 13 28 false true", "button 1 false"}
	atClose := make(chan []string, 1)
	draining, unblock, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	finishWorker := sync.OnceFunc(func() { close(unblock) })
	defer finishWorker()
	go func() {
		defer close(done)
		s.finishStreaming(func() { atClose <- effects.snapshot() }, func() {
			close(draining)
			<-unblock
		})
	}()
	select {
	case <-draining:
	case <-time.After(2 * time.Second):
		t.Fatal("receiver never reached media drain")
	}
	if got := <-atClose; !slices.Equal(got, want) {
		t.Fatalf("before closing transport: got %v; want %v", got, want)
	}
	if !s.stop.Load() {
		t.Fatal("media was not signaled to stop")
	}
	s.setActiveDisplay(1, media.Display{DeviceName: "late switch", Width: 1920, Height: 1080})
	s.setMouseRelative(true)
	pressShutdownInputs(s)
	s.stopInput()
	if s.inputDisplay != original || s.mouseRelative || len(s.heldKey) != 0 || len(s.heldBtn) != 0 {
		t.Fatal("late input or monitor switch restored revoked state")
	}
	blockShutdownInput(t, effects, want)
	finishWorker()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("receiver did not finish after the worker drained")
	}
}

func TestReceiverInputStopSignals(t *testing.T) {
	for _, origin := range []string{"local-stop", "peer-closed", "host-close"} {
		t.Run(origin, func(t *testing.T) {
			s, effects := newShutdownSession(false)
			ended := make(chan struct{})
			switch origin {
			case "local-stop":
				s.inputLocalDone = ended
			case "peer-closed":
				s.inputPeerDone = ended
			case "host-close":
				s.h = &Host{done: ended}
			}
			pressShutdownInputs(s)
			if s.h != nil {
				s.h.closing.Store(true)
			}
			close(ended)
			// A queued event must be ignored even before the stop watcher runs.
			pressShutdownInputs(s)
			s.setMouseRelative(true)
			defer s.watchInputStop()()
			select {
			case <-effects.released:
			case <-time.After(2 * time.Second):
				t.Fatal("held input was not released independently of control/worker exit")
			}
			s.stopInput()
			blockShutdownInput(t, effects, []string{"key 13 28 true true", "button 1 true", "key 13 28 false true", "button 1 false"})
		})
	}
}

func TestReceiverInputWatchHasNoNativeEffects(t *testing.T) {
	s, effects := newShutdownSession(true)
	s.setActiveDisplay(0, media.Display{DeviceName: "watch", Width: 800, Height: 600})
	s.setMouseRelative(true)
	pressShutdownInputs(s)
	s.finishStreaming(func() {}, func() {})
	if s.devName != "watch" || !s.stop.Load() {
		t.Fatal("read-only media lifecycle was changed")
	}
	blockShutdownInput(t, effects, nil)
}

func TestReceiverInputRejections(t *testing.T) {
	button := proto.InputEvent{Type: proto.InMouseBtn, P1: 1, P2: 1}
	key := proto.InputEvent{Type: proto.InKey, P1: 13, P2: 28, P3: 1}
	t.Run("reconnect", func(t *testing.T) {
		total := 7 // Failures from an earlier connection in the same process.
		s, _ := newShutdownSession(false)
		s.inputOps.rejected = func() int { return total }
		s.applyInput(button)
		if s.inputRejected != 0 {
			t.Errorf("new session inherited %d failures", s.inputRejected)
		}
		s.inputOps.button = func(int, bool) { total++ }
		s.applyInput(button)
		if s.inputRejected != 1 {
			t.Errorf("session failures = %d, want 1", s.inputRejected)
		}
	})
	for _, name := range []string{"first-event", "key-up", "virtual-key-up", "text", "disconnect"} {
		t.Run(name, func(t *testing.T) {
			s, _ := newShutdownSession(false)
			total := 0
			s.inputOps.rejected = func() int { return total }
			s.inputOps.key = func(_, _ int, down, _ bool) {
				if !down {
					total++
				}
			}
			switch name {
			case "first-event":
				s.inputOps.button = func(int, bool) { total++ }
				s.applyInput(button)
			case "key-up", "virtual-key-up":
				s.applyInput(key)
				up := key
				up.P3 = 0
				if name == "virtual-key-up" {
					up.P2 = 0 // Legacy release must use the held scan.
				}
				s.applyInput(up)
			case "text":
				s.inputOps.text = func(string) { total++ }
				s.typeText("test")
			case "disconnect":
				s.applyInput(key)
				s.stopInput()
				s.stopInput()
			}
			if total != 1 || s.inputRejected != 1 {
				t.Fatalf("simulated failures = %d, session = %d, want 1 each", total, s.inputRejected)
			}
		})
	}
}

func TestReceiverInputTerminalRejection(t *testing.T) {
	s, _ := newShutdownSession(false)
	pressShutdownInputs(s)
	owner := proto.WindowStream{ID: 7, Stream: 1}
	s.inputOwner = owner
	rejects := 0
	s.inputOps.rejected = func() int { return rejects }
	s.inputOps.button = func(int, bool) { rejects++ }
	s.inputOps.key = func(int, int, bool, bool) { rejects++ }
	s.stopInput()
	// A delayed blur must not try those releases on a later desktop.
	s.releaseApp(owner)
	s.stopInput()
	if rejects != 2 || s.inputRejected != 2 || len(s.heldKey)+len(s.heldBtn) != 0 {
		t.Fatalf("terminal release attempts = %d, failures = %d, held = %d", rejects, s.inputRejected, len(s.heldKey)+len(s.heldBtn))
	}
}

func TestReceiverInputDisconnectMidRelease(t *testing.T) {
	s, effects := newShutdownSession(false)
	viewer, server := watchTestPipe(t)
	s.c = server
	var moves, dx, dy int
	s.inputOps.relative = func(x, y int) { moves++; dx += x; dy += y }
	s.inputOps.wheel = func(delta int) { effects.add(fmt.Sprintf("wheel %d", delta)) }
	var burst bytes.Buffer
	write := func(e proto.InputEvent) {
		t.Helper()
		if err := proto.WriteMsg(&burst, proto.CtrlInputEvent, e.Marshal()); err != nil {
			t.Fatal(err)
		}
	}
	write(proto.InputEvent{Type: proto.InKey, P1: 'W', P2: 17, P3: 1})
	write(proto.InputEvent{Type: proto.InMouseBtn, P1: 2, P2: 1})
	for range 1024 {
		write(proto.InputEvent{Type: proto.InMouseRel, P1: 3, P2: -5})
	}
	write(proto.InputEvent{Type: proto.InMouseWheel, P1: -120})
	write(proto.InputEvent{Type: proto.InKey, P1: 'W', P2: 17})
	write(proto.InputEvent{Type: proto.InMouseBtn, P1: 2})
	burst.Truncate(burst.Len() - 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.controlLoop()
		s.finishStreaming(func() { server.Close() }, func() {})
	}()
	if _, err := viewer.Write(burst.Bytes()); err != nil {
		t.Fatal(err)
	}
	viewer.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("truncated release stalled shutdown")
	}
	if moves != 1024 || dx != 3072 || dy != -5120 {
		t.Fatalf("relative burst = %d moves, (%d,%d)", moves, dx, dy)
	}
	blockShutdownInput(t, effects, []string{"key 87 17 true false", "button 2 true", "wheel -120", "key 87 17 false false", "button 2 false"})
}
