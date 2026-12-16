package host

import (
	"sync"
	"testing"
	"time"

	"opengv/internal/proto"
)

func TestPreviewPeriodicKeyGuard(t *testing.T) {
	now := time.Unix(120, 0)
	last := now.Add(-10 * time.Second)
	same := frameDamage{identical: true}
	eligible := func() *session {
		return &session{
			h: &Host{localAssistance: true}, limitedAssist: true,
			nvenc: true, repair: &videoRepairSender{}, videoTailV1: 1,
			pacing: streamPacing{enabled: true, verified: true, repeatSince: now.Add(-time.Second), repeatAt: now.Add(-time.Millisecond)},
		}
	}
	for _, tc := range []struct {
		name   string
		change func(*session)
	}{
		{"account", func(s *session) { s.desktop = &desktopMediaLink{} }},
		{"old LAN", func(s *session) { s.repair = nil }},
		{"unconfirmed tail", func(s *session) { s.videoTailV1 = 0 }},
		{"watch", func(s *session) { s.watchOnly = true }},
		{"web", func(s *session) { s.h.webInvite = true }},
		{"not admitted", func(s *session) { s.limitedAssist = false }},
		{"MFT", func(s *session) { s.nvenc = false }},
		{"disabled", func(s *session) { s.pacing.enabled = false }},
		{"unverified", func(s *session) { s.pacing.verified = false }},
		{"pending", func(s *session) { s.pacing.pending = true }},
		{"input hold", func(s *session) { s.pacing.interactiveUntil = now.Add(time.Millisecond) }},
		{"refining", func(s *session) { s.pacing.repeatSince = now.Add(-stillArm + 1) }},
		{"sparse", func(s *session) { s.pacing.repeatAt = now.Add(-stillGap - 1) }},
		{"restart", func(s *session) { s.pacing.newSource() }},
	} {
		s := eligible()
		tc.change(s)
		if !s.periodicKeyDue(now, last, same, false) || s.periodicKeyDue(now.Add(-1), last, same, false) {
			t.Errorf("changed normal clock: %s", tc.name)
		}
	}
	s := eligible()
	if s.periodicKeyDue(now, last, same, false) || !s.periodicKeyDue(now, last, same, true) ||
		!s.periodicKeyDue(now, last, frameDamage{tiny: tinyFixture}, false) ||
		!s.periodicKeyDue(now, last, frameDamage{}, false) {
		t.Fatal("only exact, noninteractive repaints may defer the periodic key")
	}
	if s.pacing.choose(now, true, false, same, false, true, false) != offerFrame {
		t.Fatal("explicit IDR deferred")
	}
}

func TestPreviewRepaintKeyDeadline(t *testing.T) {
	for _, fps := range []int{30, 60, 144, 240} {
		s := session{h: &Host{localAssistance: true}, limitedAssist: true, nvenc: true, repair: &videoRepairSender{}}
		p := &s.pacing
		p.start(true, false, false)
		start := time.Unix(1, 0)
		lastKey := start
		var keys, offered int
		for i := 0; i <= 31*fps; i++ {
			now := start.Add(time.Duration(i) * time.Second / time.Duration(fps))
			d := frameDamage{identical: i > 0}
			due := s.periodicKeyDue(now, lastKey, d, false)
			if due != (i == 30*fps) {
				t.Fatalf("fps=%d frame=%d periodic=%t", fps, i, due)
			}
			switch p.choose(now, true, false, d, false, i == 0, due) {
			case offerFrame:
				if i >= fps*10 && i < fps*30 {
					offered++
				}
				if i == 0 || due {
					keys++
					lastKey = now
					p.keyWritten()
				}
				s.videoTailV1 = uint32(i + 1)
				if !p.written(p.latest) {
					t.Fatal("missing receipt")
				}
			case skipFrame:
				if due || i == 0 || i > 30*fps && now.Sub(lastKey) < stillArm {
					t.Fatal("key or refinement suppressed", i)
				}
			default:
				t.Fatal("unexpected replay", i)
			}
		}
		if keys != 2 || offered < 36 || offered > 40 {
			t.Fatalf("fps=%d keys=%d steady refreshes=%d", fps, keys, offered)
		}
		// An earlier encoder-selected key also restores full-rate refinement.
		if !p.repeating(start.Add(31 * time.Second)) {
			t.Fatal("repeats not rearmed")
		}
		tag := p.latest
		p.keyWritten()
		if p.latest != tag || p.pending || !p.verified || p.choose(start.Add(31*time.Second+time.Millisecond), true, false, frameDamage{identical: true}, false, false, false) != offerFrame {
			t.Fatal("encoder-selected IDR lost its receipt or left the old repeat window armed")
		}
	}
}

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
