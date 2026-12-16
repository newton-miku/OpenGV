package host

import (
	"sync"
	"testing"
	"time"

	"opengv/internal/proto"
)

func TestVideoInteractionSustainedFeedback(t *testing.T) {
	for _, tc := range []struct {
		name     string
		down, up proto.InputEvent
		damage   frameDamage
	}{
		{
			"key", proto.InputEvent{Type: proto.InKey, P1: 65, P2: 30, P3: 1},
			proto.InputEvent{Type: proto.InKey, P1: 65}, frameDamage{tiny: tinyFixture},
		},
		{
			"mouse", proto.InputEvent{Type: proto.InMouseBtn, P1: 2, P2: 1},
			proto.InputEvent{Type: proto.InMouseBtn, P1: 2}, frameDamage{identical: true},
		},
		{
			// Android long-press drag sends button down and no repeat until up.
			"touch-drag", proto.InputEvent{Type: proto.InMouseBtn, P1: 1, P2: 1},
			proto.InputEvent{Type: proto.InMouseBtn, P1: 1}, frameDamage{tiny: tinyFixture},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := newShutdownSession(false)
			p := &s.pacing
			p.start(true, false, false)
			now := time.Unix(1, 0)
			step := func(d frameDamage, wantInput bool) frameChoice {
				t.Helper()
				now = now.Add(10 * time.Millisecond)
				input := s.videoInteraction(d)
				if input != wantInput || s.videoInput.Load() {
					t.Fatalf("at %v: interaction = %t, want %t and no pending pulse", now, input, wantInput)
				}
				choice := p.choose(now, true, false, d, input, false, false)
				if choice == offerFrame && !p.written(p.latest) {
					t.Fatal("lost capture tag")
				}
				return choice
			}

			s.applyInput(tc.down)
			if step(frameDamage{}, true) != offerFrame || s.videoInteraction(frameDamage{}) {
				t.Fatal("ordinary frame must forward the down pulse exactly once")
			}
			// Outlast both the one-shot input window and coalescing warmup.
			for i := range 200 {
				if step(tc.damage, true) != offerFrame {
					t.Fatalf("suppressed feedback at held frame %d", i)
				}
			}
			s.applyInput(tc.up)
			if step(tc.damage, true) != offerFrame {
				t.Fatal("release should wake once and clear the hold")
			}
			for range 200 {
				if step(tc.damage, false) == skipFrame {
					return
				}
			}
			t.Fatal("coalescing did not resume after release")
		})
	}
}

func TestVideoInteractionPartialRelease(t *testing.T) {
	s, _ := newShutdownSession(false)
	pressShutdownInputs(s)
	same := frameDamage{identical: true}
	if !s.videoInteraction(same) || s.videoInput.Load() {
		t.Fatal("a hold must not mask pulse consumption")
	}
	s.applyInput(proto.InputEvent{Type: proto.InMouseBtn, P1: 1})
	if !s.videoInteraction(frameDamage{}) || !s.videoInteraction(same) {
		t.Fatal("mouse up lost the still-held key")
	}
	s.inputMu.Lock()
	s.changeInputOwner(proto.WindowStream{ID: 1, Stream: 1})
	s.inputMu.Unlock()
	if s.videoInteraction(same) {
		t.Fatal("old owner kept the video active after releaseAll")
	}
}

func TestVideoInteractionInputGate(t *testing.T) {
	done := make(chan struct{})
	close(done)
	for name, s := range map[string]*session{
		"watch":      {watchOnly: true},
		"stopped":    {inputStopped: true},
		"local-done": {inputLocalDone: done},
		"peer-done":  {inputPeerDone: done},
		"consent":    {apps: &appWindowHub{prompt: true}},
	} {
		// A terminal signal can precede releaseAll by a scheduling turn.
		s.heldBtn = map[int]bool{1: true}
		if s.videoInteraction(frameDamage{tiny: tinyFixture}) || s.videoInteraction(frameDamage{identical: true}) {
			t.Errorf("%s: stale input kept the video active", name)
		}
	}
}

func TestVideoInteractionContention(t *testing.T) {
	s := &session{}
	for name, mu := range map[string]*sync.Mutex{"input": &s.inputMu, "held": &s.heldMu} {
		t.Run(name, func(t *testing.T) {
			mu.Lock()
			result := make(chan [4]bool, 1)
			go func() {
				result <- [4]bool{
					s.videoInteraction(frameDamage{tiny: tinyFixture}),
					s.videoInteraction(frameDamage{identical: true}),
					s.videoInteraction(frameDamage{tiny: [4]int32{4, 0, 4, 8}}),
					s.videoInteraction(frameDamage{tiny: [4]int32{0, 4, 8, 3}}),
				}
			}()
			select {
			case got := <-result:
				mu.Unlock()
				if got != [4]bool{true, true, false, false} {
					t.Fatalf("unexpected candidate decisions: %v", got)
				}
			case <-time.After(2 * time.Second):
				mu.Unlock()
				t.Fatal("video worker blocked on input")
			}
			if s.videoInteraction(frameDamage{identical: true}) {
				t.Fatal("contention left an idle session active")
			}
		})
	}
}

func TestVideoInteractionConcurrentRelease(t *testing.T) {
	s, _ := newShutdownSession(false)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 256 {
			pressShutdownInputs(s)
			s.inputMu.Lock()
			s.releaseAll()
			s.inputMu.Unlock()
		}
	}()
	for range 1024 {
		s.videoInteraction(frameDamage{tiny: tinyFixture})
	}
	<-done
	s.videoInteraction(frameDamage{}) // consume any last pulse before checking the maps
	if s.videoInteraction(frameDamage{tiny: tinyFixture}) || s.videoInteraction(frameDamage{identical: true}) {
		t.Fatal("releaseAll left a held input")
	}
}
