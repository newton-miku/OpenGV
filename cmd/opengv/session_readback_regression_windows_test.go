package main

import (
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"opengv/internal/media"
	"opengv/internal/proto"
)

func TestSessionReadbackWarmupCancelDuringHead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newReadbackDecoder()
		d.head = readbackReply{result: media.ReadbackHeld, delay: 10 * time.Millisecond}
		d.next.result = media.ReadbackReplaced
		start := time.Now()
		r := d.start(readbackBurst(1, "IABCD"))
		defer r.cancel()

		// B is already out of the FIFO, but A's Feed hasn't returned.
		time.Sleep(d.head.delay / 2)
		synctest.Wait()
		r.checkPath(t, "d3d11", true)
		if len(r.units) != 2 {
			t.Fatalf("expected B reserved and C/D still queued: queued=%d", len(r.units))
		}
		r.cancel()
		select {
		case err := <-r.done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(d.head.delay):
			t.Fatal("decoder did not exit after A returned")
		}
		if elapsed := time.Since(start); elapsed < d.head.delay {
			t.Fatalf("worker exited at %v before A's %v Feed finished", elapsed, d.head.delay)
		}
		// Close may discard the private copy; neither B nor the remaining
		// backlog should be submitted to drain it.
		want := []string{"I", "head:A"}
		if d.closes != 1 || !slices.Equal(d.calls, want) || d.feeds != 2 || d.shown != "I" {
			t.Fatalf("after cancel: closes=%d feeds=%v shown=%q", d.closes, d.calls, d.shown)
		}
		r.wire.keyframesOnly(t, 0)
	})
}

func TestSessionReadbackWarmupQualityChange(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*liveQualityState)
	}{
		{"stable 120 Hz", nil},
		{"applied 119 Hz", func(q *liveQualityState) { q.appliedFPS = 119 }},
		{"switched to 1080p", func(q *liveQualityState) { q.negWidth, q.negHeight = 1920, 1080 }},
		{"below UHD width", func(q *liveQualityState) { q.negWidth -= 2 }},
		{"below UHD height", func(q *liveQualityState) { q.negHeight -= 2 }},
		{"pending 60 Hz", func(q *liveQualityState) {
			q.pendingSettings = proto.QualitySettings{ID: 1, Kbps: 20000, FPS: 60}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				server := readbackServer()
				server.FPS = 120
				d := newReadbackDecoder()
				d.firstFeedDelay = 40 * time.Millisecond
				d.head.result, d.next.result = media.ReadbackHeld, media.ReadbackReplaced
				units := readbackQueue(readbackBurst(1, "IABCD"))
				r := startDecodeRigForServer(server, units, false, false, true, d.open, d.setup, func(l *liveLink) {
					q := &l.presenter.model.quality
					q.appliedFPS = int32(server.FPS)
					q.negWidth, q.negHeight = int(server.Width), int(server.Height)
				})
				defer r.cancel()

				// Change only the live model after warmup starts, while I is
				// decoding. A/B have identical backlog and age in every case.
				time.Sleep(d.firstFeedDelay / 2)
				synctest.Wait()
				r.checkPath(t, "pending", false)
				if len(r.units) != 4 {
					t.Fatalf("expected only I in flight: queued=%d", len(r.units))
				}
				if tc.change != nil {
					r.link.presenter.update(func(m *liveSessionModel) { tc.change(&m.quality) })
				}
				time.Sleep(d.firstFeedDelay / 2)
				synctest.Wait()
				if tc.change == nil {
					d.check(t, r, []string{"I", "head:A", "next:B", "C", "D"}, "IBCD", 1)
				} else {
					d.check(t, r, []string{"I", "A", "B", "C", "D"}, "IABCD", 0)
				}
				r.wire.keyframesOnly(t, 0)
			})
		})
	}
}

// A Tail restores A but leaves B buffered. Until the next IDR, each
// ordinary Feed produces one valid picture, always the previous AU's.
type laggingReadbackDecoder struct {
	*readbackDecoder
	pending byte
}

func (d *laggingReadbackDecoder) FeedReadbackPair(au []byte, head bool) media.ReadbackResult {
	result := d.readbackDecoder.FeedReadbackPair(au, head)
	if result == media.ReadbackTail {
		d.pending = au[len(au)-1]
	}
	return result
}

func (d *laggingReadbackDecoder) Feed(au []byte) {
	d.readbackDecoder.Feed(au)
	if sessionHasIDR(au) {
		d.pending = 0
	} else if d.pending != 0 {
		d.pix[0], d.pending = d.pending, d.pix[0]
	}
}

func TestSessionReadbackWarmupDelayedTail(t *testing.T) {
	for _, mode := range []string{"unanswered", "keyframe after first request"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := &laggingReadbackDecoder{readbackDecoder: newReadbackDecoder()}
				d.head.result = media.ReadbackHeld
				d.next = readbackReply{result: media.ReadbackTail, pixels: "A"}
				open := func(int, int, int, bool) (liveVideoDecoder, error) { return d, nil }
				units := readbackBurst(1, "IABCDEFG")
				r := startDecodeRigForServer(readbackServer(), readbackQueue(units[:5]), false, false, true, open, d.setup)
				defer r.cancel()

				// E/F/G arrive at 0.75, 1.5 and 2.25 ticks. No tick through
				// tick 3 has seen a full quiet interval since the latest P.
				for _, u := range units[5:] {
					time.Sleep(3 * liveDisplayIDRInterval / 4)
					u.queuedAt = time.Now()
					r.units <- u
					synctest.Wait()
				}
				calls := []string{"I", "head:A", "next:B", "C", "D", "E", "F", "G"}
				d.check(t, r, calls, "IABCDEF", 0)
				time.Sleep(liveDisplayIDRInterval - time.Nanosecond)
				synctest.Wait()
				r.wire.keyframesOnly(t, 0)
				decoderTicks(1)
				r.wire.keyframesOnly(t, 1)

				if mode == "unanswered" {
					decoderTicks(1)
					r.wire.keyframesOnly(t, 2)
					decoderTicks(1)
					r.wire.keyframesOnly(t, 3)
					decoderTicks(8)
					r.wire.keyframesOnly(t, 3)
					d.check(t, r, calls, "IABCDEF", 0)
					return
				}

				// Answer before the budget runs out. K alone must stop retries,
				// and an on-time P after K must not re-arm the old tail.
				next := readbackBurst(9, "KL")
				r.units <- next[0]
				synctest.Wait()
				decoderTicks(2)
				r.wire.keyframesOnly(t, 1)
				d.check(t, r, append(calls, "K"), "IABCDEFK", 0)
				next[1].queuedAt = time.Now()
				r.units <- next[1]
				synctest.Wait()
				decoderTicks(6)
				r.wire.keyframesOnly(t, 1)
				d.check(t, r, append(calls, "K", "L"), "IABCDEFKL", 0)
			})
		})
	}
}
