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
	for _, dt := range []time.Duration{periodicKey - 50*time.Millisecond, 12 * time.Second} {
		t.Run(dt.String(), func(t *testing.T) {
			checkWakePointerBeforeClick(t, last, last.Add(dt))
		})
	}
}

func checkWakePointerBeforeClick(t *testing.T, last, at time.Time) {
	t.Helper()
	pointer := media.FrameActivity{Known: true, Pointer: true, Width: 3840, Height: 2160}
	for _, mode := range []string{"click", "position then click", "continued motion", "unknown", "combined", "key", "request", "restart"} {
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
			// In the crossing case the pointer lands at 9.95s and the
			// desktop at 10.02s. No second input pulse is required.
			now := at.Add(70 * time.Millisecond)
			if mode == "position then click" {
				now = at.Add(inputHold - 1)
			} else if mode == "continued motion" {
				now = at.Add(inputHold)
			}
			if mode != "click" && mode != "position then click" {
				if !s.periodicKeyDue(now, last, frameDamage{}, true) {
					t.Fatal("extended the wake window")
				}
				return
			}
			if s.periodicKeyDue(now, last, frameDamage{}, false) ||
				p.choose(now, true, false, frameDamage{}, false, false, false) != offerFrame || !p.written(p.latest) {
				t.Fatal("desktop feedback delayed or forced to a keyframe")
			}
			if !s.periodicKeyDue(now, last, frameDamage{}, true) {
				t.Fatal("a second presentation reused the pointer wake")
			}
		})
	}
}

func TestPreviewWakePointerWindowStart(t *testing.T) {
	last := time.Unix(100, 0)
	deadline := last.Add(periodicKey)
	for _, delta := range []time.Duration{-1, 0, 1} {
		s := wakeSession(last)
		p := &s.pacing
		at := deadline.Add(-inputHold + delta)
		// Input was consumed by an idle timeout, not by the pointer.
		if p.choose(at.Add(-time.Millisecond), false, true, frameDamage{}, true, false, false) != skipFrame {
			t.Fatal("input manufactured an idle frame")
		}
		d := s.pacingDamage(media.FrameActivity{Known: true, Pointer: true})
		if s.periodicKeyDue(at, last, d, false) ||
			p.choose(at, true, false, d, false, false, false) != offerFrame || !p.written(p.latest) {
			t.Fatal("pointer was delayed or forced to a keyframe")
		}
		if due := s.periodicKeyDue(deadline, last, frameDamage{}, false); due != (delta <= 0) {
			t.Fatalf("pointer age %v at deadline: periodic = %v", inputHold-delta, due)
		}
	}
}

func TestPreviewWakePointerOutlivesInputPulse(t *testing.T) {
	last := time.Unix(100, 0)
	deadline := last.Add(periodicKey)
	s := wakeSession(last)
	p := &s.pacing
	if p.choose(deadline.Add(-300*time.Millisecond), false, true, frameDamage{}, true, false, false) != skipFrame {
		t.Fatal("input alone created a frame")
	}
	d := s.pacingDamage(media.FrameActivity{Known: true, Pointer: true})
	for _, offset := range []time.Duration{-100, -20} {
		// The second pointer is still in the wake window, even though
		// the input pulse which armed the first one is no longer hot.
		at := deadline.Add(offset * time.Millisecond)
		if s.periodicKeyDue(at, last, d, false) ||
			p.choose(at, true, false, d, false, false, false) != offerFrame || !p.written(p.latest) {
			t.Fatal("pointer did not arrive immediately")
		}
	}
	later := s.pacing
	at := deadline.Add(20 * time.Millisecond)
	if s.periodicKeyDue(at, last, frameDamage{}, false) ||
		p.choose(at, true, false, frameDamage{}, false, false, false) != offerFrame || !p.written(p.latest) {
		t.Fatal("first feedback after pointer forced a periodic IDR")
	}
	if !s.periodicKeyDue(at, last, frameDamage{}, false) {
		t.Fatal("second desktop presentation reused the wake")
	}
	s.pacing = later
	if !s.periodicKeyDue(deadline.Add(150*time.Millisecond), last, frameDamage{}, false) {
		t.Fatal("second pointer extended the wake interval")
	}
}

func TestPreviewWakePointerConsumption(t *testing.T) {
	last := time.Unix(100, 0)
	deadline := last.Add(periodicKey)
	at := deadline.Add(-210 * time.Millisecond)
	for _, tc := range []struct {
		name           string
		fresh, needKey bool
		want           frameChoice
	}{
		{"idle timeout", false, false, skipFrame},
		{"request on timeout", false, true, replayFrame},
		{"desktop before deadline", true, false, offerFrame},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := wakeSession(last)
			p := &s.pacing
			d := s.pacingDamage(media.FrameActivity{Known: true, Pointer: true})
			if s.periodicKeyDue(at, last, d, true) ||
				p.choose(at, true, false, d, true, false, false) != offerFrame || !p.written(p.latest) {
				t.Fatal("pointer wake failed")
			}
			now := at.Add(200 * time.Millisecond)
			due := s.periodicKeyDue(now, last, frameDamage{}, false)
			got := p.choose(now, tc.fresh, !tc.fresh, frameDamage{}, false, tc.needKey, due)
			if due || got != tc.want || got == offerFrame && !p.written(p.latest) {
				t.Fatalf("before deadline: periodic=%v choice=%v, want %v", due, got, tc.want)
			}
			// A request must cancel the window even if LastFrame misses
			// and cached is never called. Only an idle timeout preserves it.
			if due := s.periodicKeyDue(deadline, last, frameDamage{}, false); due != (tc.needKey || tc.fresh) {
				t.Fatalf("periodic at deadline = %v", due)
			}
		})
	}
}

func TestPreviewWakePointerHistoryAtDeadline(t *testing.T) {
	last := time.Unix(100, 0)
	deadline := last.Add(periodicKey)
	at := deadline.Add(-50 * time.Millisecond)
	for _, tc := range []struct {
		name    string
		prepare func(*session)
		wantDue bool
	}{
		{"before IDR write", func(s *session) { s.pacing.lastOffer = last.Add(-1) }, true},
		{"IDR only", func(s *session) { s.pacing.lastOffer = last }, true},
		{"after IDR write", func(s *session) { s.pacing.lastOffer = last.Add(1) }, false},
		{"short quiet", func(s *session) { s.pacing.lastOffer = at.Add(-stillArm + 1) }, true},
		{"exact quiet", func(s *session) { s.pacing.lastOffer = at.Add(-stillArm) }, false},
		{"pending", func(s *session) { s.pacing.pending = true }, true},
		{"unverified", func(s *session) { s.pacing.verified = false }, true},
		{"no watermark", func(s *session) { s.videoTailV1 = 0 }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := wakeSession(last)
			tc.prepare(s)
			p := &s.pacing
			d := s.pacingDamage(media.FrameActivity{Known: true, Pointer: true})
			due := s.periodicKeyDue(at, last, d, true)
			if due || p.choose(at, true, false, d, true, false, due) != offerFrame {
				t.Fatal("early refresh or suppressed pointer")
			}
			// The pointer's own successful write must not supply the
			// missing evidence for the picture it woke up from.
			s.videoTailV1++
			if !p.written(p.latest) || p.pending {
				t.Fatal("pointer was not confirmed")
			}
			if got := s.periodicKeyDue(deadline, last, frameDamage{}, true); got != tc.wantDue {
				t.Fatalf("periodic key at deadline = %v, want %v", got, tc.wantDue)
			}
		})
	}
}
