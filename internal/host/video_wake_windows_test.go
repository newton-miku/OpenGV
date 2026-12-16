package host

import (
	"testing"
	"time"

	"opengv/internal/media"
)

func wakeSession(last time.Time) *session {
	s := &session{h: &Host{localAssistance: true}, limitedAssist: true, nvenc: true, repair: &videoRepairSender{}, videoTailV1: 17}
	p := &s.pacing
	p.start(true, false, false)
	for i := 0; i <= 60; i++ {
		at := last.Add(time.Duration(i) * time.Second / 60)
		if p.choose(at, true, false, frameDamage{identical: i > 0}, false, i == 0, false) == offerFrame {
			p.written(p.latest)
		}
	}
	return s
}

func TestPreviewOneShotWake(t *testing.T) {
	last := time.Unix(100, 0)
	for _, dt := range []time.Duration{10 * time.Second, 12 * time.Second, 30 * time.Second, 5 * time.Minute} {
		for _, mode := range []string{"input", "pending input", "tiny", "request"} {
			t.Run(dt.String()+"/"+mode, func(t *testing.T) {
				s := wakeSession(last)
				p := &s.pacing
				at := last.Add(dt)
				for i := 1; i <= 8; i++ {
					k := at.Add(-time.Duration(9-i) * 200 * time.Millisecond)
					input := mode == "pending input" && i == 8
					if p.choose(k, false, true, frameDamage{}, input, false, s.periodicKeyDue(k, last, frameDamage{}, input)) != skipFrame {
						t.Fatal("deadline manufactured an idle frame")
					}
				}
				d := frameDamage{}
				if mode == "tiny" {
					d.tiny = tinyFixture
				}
				input, request := mode == "input" || mode == "request", mode == "request"
				periodic := s.periodicKeyDue(at, last, d, input)
				tag := p.latest
				if periodic || p.choose(at, true, false, d, input, request, periodic) != offerFrame || !p.pending || p.latest == tag {
					t.Fatalf("wake held or forced a periodic IDR: periodic=%v pending=%v", periodic, p.pending)
				}
				if request {
					p.keyWritten()
				}
				if !p.written(p.latest) {
					t.Fatal("request or receipt lost")
				}
				if request {
					if s.periodicKeyDue(at.Add(periodicKey-1), at, d, true) ||
						!s.periodicKeyDue(at.Add(periodicKey), at, d, true) {
						t.Fatal("explicit refresh failed to reset the clock")
					}
					return
				}
				for _, later := range []time.Duration{time.Millisecond, time.Minute} {
					if !s.periodicKeyDue(at.Add(later), last, d, input) {
						t.Fatal("second wake renewed the single-use exception")
					}
				}
			})
		}
	}
}

func TestPreviewOneShotWakeRequiresTrustedHistory(t *testing.T) {
	last := time.Unix(100, 0)
	at := last.Add(12 * time.Second)
	for _, tc := range []struct {
		name   string
		change func(*session)
	}{
		{"no post-key offer", func(s *session) { s.pacing.lastOffer = last }},
		{"previous clock deadline spent", func(s *session) { s.pacing.lastOffer = last.Add(periodicKey) }},
		{"reopened", func(s *session) { s.pacing.newSource() }},
		{"forced", func(s *session) { s.needsIDR = true }},
		{"pending", func(s *session) { s.pacing.pending = true }},
		{"disabled", func(s *session) { s.pacing.enabled = false }},
		{"unverified", func(s *session) { s.pacing.verified = false }},
		{"unattributed", func(s *session) { s.pacing.written(0) }},
		{"no watermark", func(s *session) { s.videoTailV1 = 0 }},
		{"no repair", func(s *session) { s.repair = nil }},
		{"account", func(s *session) { s.desktop = &desktopMediaLink{} }},
		{"watch", func(s *session) { s.watchOnly = true }},
		{"invitation", func(s *session) { s.h.webInvite = true }},
		{"not admitted", func(s *session) { s.limitedAssist = false }},
		{"MFT", func(s *session) { s.nvenc = false }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := wakeSession(last)
			tc.change(s)
			if !s.periodicKeyDue(at, last, frameDamage{tiny: tinyFixture}, true) {
				t.Fatal("unqualified wake changed the clock")
			}
		})
	}
	if !wakeSession(last).periodicKeyDue(at, last, frameDamage{}, false) {
		t.Fatal("unclassified motion deferred a periodic IDR")
	}
}

func TestPreviewWakeQuietBoundary(t *testing.T) {
	last := time.Unix(100, 0)
	at := last.Add(periodicKey)
	for _, quiet := range []time.Duration{stillArm - 1, stillArm, stillArm + 1} {
		s := wakeSession(last)
		s.pacing.lastOffer = at.Add(-quiet)
		if due := s.periodicKeyDue(at, last, frameDamage{}, true); due != (quiet < stillArm) {
			t.Fatalf("quiet=%v: periodic=%v", quiet, due)
		}
	}
	s := wakeSession(last)
	p := &s.pacing
	if p.choose(at.Add(-800*time.Millisecond), true, false, frameDamage{}, false, false, false) != offerFrame ||
		p.choose(at.Add(-610*time.Millisecond), false, true, frameDamage{}, false, false, false) != replayFrame {
		t.Fatal("no delayed tail")
	}
	tag := p.latest
	p.cached(at.Add(-610 * time.Millisecond))
	if !p.written(tag) || p.pending || !s.periodicKeyDue(at, last, frameDamage{}, true) {
		t.Fatal("a real replay was mistaken for an idle interval")
	}
}

func TestPreviewWakePointerBeforeClick(t *testing.T) {
	last := time.Unix(100, 0)
	at := last.Add(12 * time.Second)
	pointer := media.FrameActivity{Known: true, Pointer: true, Width: 3840, Height: 2160}
	for _, mode := range []string{"position then click", "continued motion", "unknown", "combined", "key", "request", "restart"} {
		t.Run(mode, func(t *testing.T) {
			s := wakeSession(last)
			p := &s.pacing
			a := pointer
			a.Known, a.NewContent = mode != "unknown", mode == "combined"
			d := s.pacingDamage(a)
			due := s.periodicKeyDue(at, last, d, true)
			if due || p.choose(at, true, false, d, true, mode == "request", due) != offerFrame || !p.written(p.latest) {
				t.Fatal("first input delayed")
			}
			switch mode {
			case "key":
				p.keyWritten()
			case "restart":
				p.newSource()
			case "position then click", "continued motion":
				for _, dt := range []time.Duration{time.Millisecond, 20 * time.Millisecond, 90 * time.Millisecond} {
					now := at.Add(dt)
					if s.periodicKeyDue(now, last, d, true) ||
						p.choose(now, true, false, d, true, false, false) != offerFrame || !p.written(p.latest) {
						t.Fatal("pointer motion delayed")
					}
				}
			}
			if mode == "position then click" {
				now := at.Add(inputHold - 1)
				if s.periodicKeyDue(now, last, frameDamage{}, false) ||
					p.choose(now, true, false, frameDamage{}, false, false, false) != offerFrame || !p.written(p.latest) ||
					!s.periodicKeyDue(now, last, frameDamage{}, true) {
					t.Fatal("only the first real presentation may follow the click")
				}
			} else {
				when := at.Add(time.Millisecond)
				if mode == "continued motion" {
					when = at.Add(inputHold)
				}
				if !s.periodicKeyDue(when, last, frameDamage{}, true) {
					t.Fatal("extended the wake window")
				}
			}
		})
	}
}
