//go:build windows && cgo

package frameclock

import (
	"testing"
	"testing/synctest"
	"time"
)

func TestFrameClockScale(t *testing.T) {
	c := Clock{base: time.Now(), origin: 1 << 50, frequency: 10_000_000}
	for _, d := range []time.Duration{0, 100 * time.Nanosecond, 20 * time.Microsecond, 16 * time.Millisecond, 48*time.Hour + 1500*time.Microsecond} {
		if got := c.at(c.origin + int64(d/100)).Sub(c.base); got != d {
			t.Errorf("duration=%v, want %v", got, d)
		}
	}
}

func TestFrameClockFallback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var c Clock
		t0 := c.Now()
		time.Sleep(30 * time.Microsecond)
		if c.Now().Sub(t0) != 30*time.Microsecond {
			t.Fatal("zero clock did not use Go time")
		}
		if c.Stamp(t0) != t0 {
			t.Fatal("zero clock resampled instead of using the supplied timestamp")
		}
		c = Clock{base: t0, origin: 10, frequency: 10_000_000}
		if !c.at(-1).Equal(time.Now()) || !c.at(9).Equal(time.Now()) {
			t.Fatal("counter failure did not fall back to Go time")
		}
		c.origin = 1<<63 - 1 // force an invalid counter reading
		if !c.Stamp(t0).IsZero() {
			t.Fatal("failed counter supplied a mixed-clock endpoint")
		}
	})
}

func TestFrameClockNative(t *testing.T) {
	c := New()
	if c.frequency == 0 {
		t.Skip("QPC unavailable")
	}
	prev := c.Now()
	for range 2048 {
		now := c.Now()
		if now.Before(prev) {
			t.Fatal("nonmonotonic video timer")
		}
		prev = now
	}
	if !prev.After(c.base) {
		t.Fatal("counter never advanced")
	}
	if c.Stamp(time.Time{}).Before(prev) {
		t.Fatal("available counter was not used")
	}
}

func BenchmarkFrameClock(b *testing.B) {
	c := New()
	b.ReportAllocs()
	for b.Loop() {
		c.Now()
	}
}
