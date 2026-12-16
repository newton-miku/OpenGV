//go:build windows && cgo

// Package frameclock times local video stages. The shared Windows time page
// can quantize sub-millisecond work to zero; QPC resolves the individual calls.
package frameclock

/*
#define WIN32_LEAN_AND_MEAN
#include <windows.h>
static long long ogv_qpc(int frequency) {
    LARGE_INTEGER value;
    BOOL ok = frequency ? QueryPerformanceFrequency(&value) : QueryPerformanceCounter(&value);
    return ok ? value.QuadPart : -1;
}
*/
import "C"

import "time"

// Ticks and Frequency return -1 when the platform counter is unavailable.
func Ticks() int64     { return int64(C.ogv_qpc(0)) }
func Frequency() int64 { return int64(C.ogv_qpc(1)) }

// Clock is immutable. Compare readings from the same clock only; keep
// deadlines and wire timestamps on their original clocks. The zero value
// uses Go time, including the virtual clock in synctest.
type Clock struct {
	base              time.Time
	origin, frequency int64
}

func New() Clock {
	freq, tick := Frequency(), Ticks()
	if freq <= 0 || tick < 0 {
		return Clock{}
	}
	return Clock{base: time.Now(), origin: tick, frequency: freq}
}

func (c Clock) Now() time.Time {
	if c.frequency <= 0 {
		return time.Now()
	}
	return c.at(Ticks())
}

// Stamp reuses an existing Go timestamp on a zero (e.g. simulated) clock.
// A failed read on an active counter invalidates the pair: the caller
// must fall back to the whole Go interval, not just one endpoint.
func (c Clock) Stamp(fallback time.Time) time.Time {
	if c.frequency <= 0 {
		return fallback
	}
	if tick := Ticks(); tick >= c.origin {
		return c.at(tick)
	}
	return time.Time{}
}

func (c Clock) at(tick int64) time.Time {
	if tick < c.origin {
		return time.Now()
	}
	// Convert a relative tick in floating point. Multiplying the raw
	// counter by 1e9 in int64 overflows during ordinary desktop sessions.
	d := float64(tick-c.origin) * float64(time.Second) / float64(c.frequency)
	return c.base.Add(time.Duration(d))
}
