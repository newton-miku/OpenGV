//go:build windows && cgo

package main

import (
	"testing"
	"time"
)

func TestBounds(t *testing.T) {
	base := config{w: 320, h: 192, fps: 30, kbps: 900, frames: 60}
	if err := base.validate(); err != nil {
		t.Fatal(err)
	}
	for _, set := range []func(*config){
		func(c *config) { c.w = 321 }, func(c *config) { c.h = 0 },
		func(c *config) { c.w, c.h = 4096, 4096 }, func(c *config) { c.fps = 0 },
		func(c *config) { c.kbps = -1 }, func(c *config) { c.frames = 11 },
	} {
		c := base
		set(&c)
		if err := c.validate(); err == nil {
			t.Errorf("accepted invalid config %+v", c)
		}
	}
}

func TestRecordCall(t *testing.T) {
	var samples []time.Duration
	samples = recordCall(samples, 100_000, 100_300, 10_000_000)
	samples = recordCall(samples, -1, 10, 1)
	samples = recordCall(samples, 10, 9, 1)
	samples = recordCall(samples, 10, 11, 0)
	if len(samples) != 1 || samples[0] != 30*time.Microsecond {
		t.Fatalf("unexpected QPC samples: %v", samples)
	}
}

func TestNearestRank(t *testing.T) {
	times := make([]time.Duration, 20)
	for i := range times {
		times[i] = time.Duration(i+1) * time.Millisecond
	}
	if quantile(times, 50) != 10*time.Millisecond || quantile(times, 95) != 19*time.Millisecond {
		t.Fatal("unexpected nearest-rank quantile")
	}
}

func TestSharedEvidence(t *testing.T) {
	for _, test := range []struct {
		dark, bright bool
		frames       int
		ok           bool
	}{
		{false, false, 100, false},
		{true, false, 100, false},
		{false, true, 100, false},
		{true, true, 1, false},
		{true, true, 2, true},
	} {
		s := sharedProbe{frames: test.frames, dark: test.dark, bright: test.bright}
		if (s.verify() == nil) != test.ok {
			t.Fatalf("unexpected verdict %+v", test)
		}
	}
}
