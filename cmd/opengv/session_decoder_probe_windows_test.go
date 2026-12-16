package main

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"opengv/internal/proto"
)

func TestSessionDecoderProbeOffer(t *testing.T) {
	const setup = 2 * time.Second // window setup is not part of the worker's wait
	const both = proto.HEVC | proto.AV1
	for _, tc := range []struct {
		name         string
		duration     time.Duration
		result, want byte
		wait         time.Duration
	}{
		{"ready during setup", setup - time.Millisecond, both, both, 0},
		{"unavailable", 0, 0, 0, 0},
		{"just in time", setup + time.Second - time.Nanosecond, proto.HEVC, proto.HEVC, time.Second - time.Nanosecond},
		{"too late", setup + 10*time.Second, proto.AV1, 0, time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var calls atomic.Int32
				p := newSessionDecoderProbe(func() byte {
					calls.Add(1)
					time.Sleep(tc.duration)
					return tc.result
				})
				start := time.Now()
				p.start(t.Context())
				p.start(t.Context())
				synctest.Wait()
				if calls.Load() != 1 || time.Since(start) != 0 {
					t.Fatal("launch blocked or started more than one probe")
				}
				time.Sleep(setup)
				synctest.Wait()

				ready := time.Now()
				var dials int
				var offer byte
				dialErr := errors.New("synthetic dial result")
				err := p.connect(t.Context(), func(mask byte) error {
					dials++
					offer = mask
					return dialErr
				})
				if elapsed := time.Since(ready); elapsed != tc.wait || err != dialErr || dials != 1 || offer != tc.want {
					t.Fatalf("wait=%v dials=%d offer=%d err=%v", elapsed, dials, offer, err)
				}
				// Even after a timeout the private owner can finish and publish
				// without a waiting receiver or a second negotiation.
				<-p.ready
				synctest.Wait()
				if p.mask != tc.result || calls.Load() != 1 || dials != 1 || offer != tc.want {
					t.Fatal("lost probe result or changed the negotiated offer")
				}
			})
		})
	}
}

func TestSessionDecoderProbeCancel(t *testing.T) {
	for _, mode := range []string{"before launch", "during wait", "already ready"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				var calls atomic.Int32
				p := newSessionDecoderProbe(func() byte {
					calls.Add(1)
					time.Sleep(10 * time.Second)
					return proto.AV1
				})
				if mode == "before launch" {
					cancel()
				}
				p.start(ctx)
				synctest.Wait()
				var want time.Duration
				switch mode {
				case "during wait":
					want = 20 * time.Millisecond
					time.AfterFunc(want, cancel)
				case "already ready":
					<-p.ready
					cancel()
				}
				start := time.Now()
				err := p.connect(ctx, func(byte) error {
					t.Error("dialed after cancellation")
					return nil
				})
				elapsed := time.Since(start)
				if mode == "before launch" {
					if calls.Load() != 0 {
						t.Fatal("started a canceled probe")
					}
				} else {
					// Let the fake finish inside the bubble, outside the measured wait.
					<-p.ready
					if calls.Load() != 1 || p.mask != proto.AV1 {
						t.Fatal("cancellation interrupted or restarted the private probe")
					}
				}
				if err != context.Canceled || elapsed != want {
					t.Fatalf("cancel returned %v after %v", err, elapsed)
				}
			})
		})
	}
}

func TestSessionDecoderProbeViewOnly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var p *sessionDecoderProbe
		start := time.Now()
		var connected bool
		err := p.connect(t.Context(), func(mask byte) error {
			connected = mask == 0
			return nil
		})
		if err != nil || !connected || time.Since(start) != 0 {
			t.Fatal("view-only path must proceed immediately without a codec probe")
		}
	})
}
