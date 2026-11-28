package host

import (
	"testing"
	"time"
)

var tinyFixture = [4]int32{20, 32, 29, 48}

func warmTiny(t *testing.T) (stillPacer, time.Time) {
	t.Helper()
	base := time.Unix(1, 0)
	var p stillPacer
	for i := 0; i < 100; i++ {
		now := base.Add(time.Duration(i) * 16 * time.Millisecond)
		if !p.encode(now, tinyFixture, false) {
			if now.Sub(base) < stillArm {
				t.Fatal("suppressed during warmup")
			}
			return p, now
		}
		p.sent(p.latest)
	}
	t.Fatal("sustained tiny damage never coalesced")
	return p, base
}

func TestStillTinyAndTail(t *testing.T) {
	p, start := warmTiny(t)
	last := start
	updates, encodes := 0, 0
	for i := 1; i <= 500; i++ {
		last = start.Add(time.Duration(i) * 16 * time.Millisecond)
		updates++
		if p.encode(last, tinyFixture, false) {
			encodes++
			p.sent(p.latest)
		}
	}
	if encodes < 35 || encodes > 40 {
		t.Fatalf("8s: %d offers encoded out of %d updates", encodes, updates)
	}
	for !p.pending {
		last = last.Add(16 * time.Millisecond)
		if p.encode(last, tinyFixture, false) {
			p.sent(p.latest)
		}
	}
	if p.waitMS() != 32 || p.flush(last, false) || !p.flush(last.Add(stillPoll), false) {
		t.Fatal("last change flush deadline lost")
	}
	if !p.flush(last.Add(2*stillPoll), false) {
		t.Fatal("no-output attempt erased tail")
	}
	p.sent(p.latest)
	if p.flush(last.Add(time.Minute), false) {
		t.Fatal("manufactured idle frame")
	}
	t.Logf("TIMELINE: %d updates in 8s, %d encoding opportunities after warmup; last-change retry verified", updates, encodes)
}

func TestStillRejectsStaleOutput(t *testing.T) {
	p, at := warmTiny(t)
	old := p.latest
	at = at.Add(16 * time.Millisecond)
	p.encode(at, tinyFixture, false)
	latest := p.latest
	p.sent(old)
	p.sent(0)
	if !p.flush(at.Add(stillPoll), false) {
		t.Fatal("older or uncorrelated output cleared the final update")
	}
	p.resetSource()
	if p.flush(at, true) || !p.encode(at, tinyFixture, false) {
		t.Fatal("replacement display inherited the previous tail or skipped its first frame")
	}
	p.sent(latest)
	if !p.flush(at, true) {
		t.Fatal("previous display confirmed the new display")
	}
	p.sent(p.latest)
	if p.flush(at, true) {
		t.Fatal("confirmed tail retried after the screen stopped changing")
	}
}

func TestStillWakeAndSparse(t *testing.T) {
	for _, tc := range []struct {
		name     string
		rect     [4]int32
		priority bool
		gap      time.Duration
	}{
		{"input-or-keyframe", tinyFixture, true, time.Millisecond},
		{"pointer-or-unknown", [4]int32{}, false, time.Millisecond},
		{"different-region", [4]int32{1, 1, 8, 8}, false, time.Millisecond},
		{"infrequent-blink", tinyFixture, false, time.Second / 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, at := warmTiny(t)
			if !p.flush(at, true) || !p.encode(at.Add(tc.gap), tc.rect, tc.priority) {
				t.Fatal("first change did not wake")
			}
			p.sent(p.latest)
			if p.pending {
				t.Fatal("stale pending after delivery")
			}
		})
	}
	var fresh stillPacer
	if fresh.flush(time.Now(), true) || !fresh.encode(time.Now(), tinyFixture, false) {
		t.Fatal("new source inherited old pixels or skipped its first frame")
	}
}
