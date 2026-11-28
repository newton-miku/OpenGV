package main

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"opengv/internal/media"
	"opengv/internal/nat"
)

func TestViewBudgetUsesOnlyFreshDirectEvidence(t *testing.T) {
	calls := 0
	route := func() (nat.ProbeResult, error) { calls++; return nat.ProbeResult{}, errors.New("no pair") }
	if viewTargetKbps(0, route) != 8000 || viewTargetKbps(9000, route) != 8000 || calls != 0 {
		t.Fatal("needless route lookup / old peer regression")
	}
	if viewTargetKbps(1000, route) != 1000 || calls != 1 {
		t.Fatal("unknown route escaped published cap")
	}
	for _, tc := range []struct {
		path, local, remote string
		target              int
	}{{"relay", "host", "relay", 1200}, {"", "host", "host", 1200}, {"direct", "", "", 1200},
		{"direct", "host", "future", 1200}, {"direct", "host", "relay", 1200}, {"direct", "srflx", "prflx", 8000}} {
		r := func() (nat.ProbeResult, error) {
			return nat.ProbeResult{Route: tc.path, LocalCandidate: tc.local, RemoteCandidate: tc.remote}, nil
		}
		if got := viewTargetKbps(1200, r); got != tc.target {
			t.Fatalf("%+v: got %d", tc, got)
		}
	}
	r := func() (nat.ProbeResult, error) {
		return nat.ProbeResult{Route: "direct", LocalCandidate: "host", RemoteCandidate: "host"}, errors.New("stale")
	}
	if viewTargetKbps(1200, r) != 1200 {
		t.Fatal("stale direct pair treated as current")
	}
}

func TestViewRelaySwitchDropsOldAUAndRestartsWithIDR(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newViewSourceFixture(t)
		info, free := f.prepare(t)
		defer free()
		g := f.grant()
		g.RelayMaxKbps = 2500
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		path := "direct"
		var targets []int
		var keys []bool
		var writes []byte
		f.source.withFrames = func(_ context.Context, _ media.Display, run func(viewSample) error) error {
			return run(func(key bool, kbps int) ([]byte, error) {
				targets = append(targets, kbps)
				keys = append(keys, key)
				tag := byte(len(targets))
				kind := byte(0x65)
				if tag == 1 {
					path = "relay"
				} // switches after sampling, before the write
				if tag == 2 {
					kind = 0x41
				} // delayed P picture after an encoder rebuild
				return []byte{0, 0, 1, kind, tag}, nil
			})
		}
		p := &fixtureViewSender{route: func() (nat.ProbeResult, error) {
			remote := "srflx"
			if path == "relay" {
				remote = "relay"
			}
			return nat.ProbeResult{Route: path, LocalCandidate: "host", RemoteCandidate: remote}, nil
		}, write: func(b []byte) error {
			writes = append(writes, b[4])
			if len(writes) == 1 {
				path = "direct"
			} else {
				cancel()
			}
			return nil
		}}
		if err := f.source.share(ctx, g, p, info); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if !slices.Equal(targets, []int{8000, 2500, 2500, 8000}) || !slices.Equal(keys, []bool{true, true, true, true}) || !slices.Equal(writes, []byte{3, 4}) {
			t.Fatalf("targets=%v key=%v AU tags=%v", targets, keys, writes)
		}
	})
}

func TestViewInvalidServerBudgetNeverOpensCapture(t *testing.T) {
	f := newViewSourceFixture(t)
	info, free := f.prepare(t)
	defer free()
	for _, cap := range []uint32{999, 200001} {
		g := f.grant()
		g.RelayMaxKbps = cap
		if err := f.source.share(t.Context(), g, &fixtureViewSender{}, info); err == nil || f.opens != 0 {
			t.Fatalf("invalid %d opened capture: %v", cap, err)
		}
	}
}
