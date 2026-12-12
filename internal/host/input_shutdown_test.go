package host

import (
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
	for _, origin := range []string{"local-stop", "peer-closed"} {
		t.Run(origin, func(t *testing.T) {
			s, effects := newShutdownSession(false)
			ended := make(chan struct{})
			if origin == "local-stop" {
				s.inputLocalDone = ended
			} else {
				s.inputPeerDone = ended
			}
			pressShutdownInputs(s)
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
					up.P2 = 0 // Legacy release resolves the held key via trackKey.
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
