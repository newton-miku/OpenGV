package main

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"opengv/internal/desktopcore"
	"opengv/internal/media"
	"opengv/internal/proto"
)

func TestSessionReadbackDeliveryClock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newReadbackDecoder()
		r := startDecodeRigForServer(readbackServer(), make(chan sessionAccessUnit, 8), false, false, true, d.open, d.setup, func(l *liveLink) {
			l.started = time.Now()
			l.presenter.apply = func(_ liveSessionModel, f liveFrame) []byte {
				if f.hasImage() && d.feeds == fastRecoveryPictures {
					time.Sleep(45 * time.Millisecond)
				}
				return nil
			}
		})
		defer r.cancel()
		for i := 1; i <= fastRecoveryPictures; i++ {
			r.send(uint16(i), i == 1)
		}
		if r.link.readbackUntil.Load() != 0 {
			t.Fatal("unfinished handoff counted as progress")
		}
		time.Sleep(45 * time.Millisecond)
		synctest.Wait()
		count, elapsed, _ := r.link.decodeStats.sample()
		if count != fastRecoveryPictures || elapsed != 0 || r.link.readbackQueueLimit(3) != readbackRegular {
			t.Fatalf("handoff was charged to Feed or the lease expired before delivery: count=%d feed=%v", count, elapsed)
		}
		time.Sleep(readbackProgress)
		if r.link.readbackQueueLimit(3) != liveQueueDepth {
			t.Fatal("delivery renewed progress beyond the normal deadline")
		}
	})
}

func TestSessionReadbackPressurePairProgress(t *testing.T) {
	for _, tc := range []string{"healthy", "growing", "late", "ambiguous", "invalidated", "forced"} {
		t.Run(tc, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				l, s := sharedTestLink(), readbackServer()
				defer l.gapTimer.Stop()
				l.pressureReadback.Store(tc != "forced")
				r := readbackBudget(l.started, s.FPS)
				r.steady = true
				time.Sleep(time.Second)
				r.completed(l, s, readNormally, media.ReadbackPlain, 1, time.Time{}, time.Now(), true, 1)
				pair := func(d time.Duration, left int, result media.ReadbackResult) {
					time.Sleep(time.Millisecond)
					r.completed(l, s, readHead, media.ReadbackHeld, 0, time.Time{}, time.Now(), true, left)
					time.Sleep(d - time.Millisecond)
					r.completed(l, s, readNext, result, 1, time.Time{}, time.Now(), true, left)
				}
				pair(r.minAge, 3, media.ReadbackReplaced)
				if l.readbackSpare.Load() != 0 {
					t.Fatal("one untrained pair earned extra capacity")
				}
				cost, queued, result := r.minAge, 3, media.ReadbackReplaced
				switch tc {
				case "growing":
					queued++
				case "late":
					cost++
				case "ambiguous":
					result = media.ReadbackTail
				case "invalidated":
					l.clearReadbackRoom()
				}
				pair(cost, queued, result)
				reserve := l.readbackSpare.Load()
				if tc != "healthy" {
					if reserve != 0 {
						t.Fatalf("unexpected reserve %d", reserve)
					}
					return
				}
				if reserve != int64(time.Since(l.started)+readbackSpike) {
					t.Fatal("missing bounded recovery")
				}
				for range 5 {
					pair(r.minAge, 3, media.ReadbackReplaced)
				}
				if l.readbackSpare.Load() != reserve || l.readbackQueueLimit(3) != readbackRegular {
					t.Fatal("repeated pairs kept a reserve alive")
				}
			})
		})
	}
}

func TestSessionReadbackPressureExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := sharedTestLink()
		defer l.gapTimer.Stop()
		l.pressureReadback.Store(true)
		time.Sleep(2 * time.Second)
		l.readbackUntil.Store(int64(time.Since(l.started) + readbackProgress))
		l.readbackSpare.Store(int64(time.Since(l.started) + readbackSpike))
		l.receiver.QueueLimit = readbackRegular + readbackBurstLimit
		time.Sleep(readbackSpike + readbackOverrun - 1)
		if l.readbackQueueLimit(3) != liveQueueDepth || l.readbackQueueLimit(5) != l.receiver.QueueLimit {
			t.Fatal("overrun should protect only an existing backlog")
		}
		l.presenter.displayRequests = make(chan int, 1)
		l.presenter.displayRequests <- 1
		if l.readbackQueueLimit(5) != liveQueueDepth {
			t.Fatal("overrun survived a switch")
		}
		<-l.presenter.displayRequests
		time.Sleep(1)
		if l.readbackQueueLimit(8) != liveQueueDepth {
			t.Fatal("stopped worker kept a reserve")
		}
	})
}

func TestSessionReadbackPressurePartialDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := sharedTestLink()
		defer l.gapTimer.Stop()
		time.Sleep(2 * time.Second)
		spare := int64(time.Since(l.started))
		l.readbackSpare.Store(spare)
		l.readbackUntil.Store(spare + int64(readbackProgress))
		l.receiver.QueueLimit = 7
		if l.readbackQueueLimit(3) != readbackRegular {
			t.Fatal("forced readback kept the automatic ceiling")
		}
		l.pressureReadback.Store(true)
		if l.readbackQueueLimit(3) != 7 || l.readbackQueueLimit(2) != readbackRegular {
			t.Fatal("partial drain must retain only the prior ceiling and only with a backlog")
		}
		l.receiver.QueueLimit = readbackRegular
		if l.readbackQueueLimit(3) != readbackRegular {
			t.Fatal("an expired reserve regrew")
		}
		l.receiver.QueueLimit = 9
		time.Sleep(readbackDrain - 1)
		if l.readbackQueueLimit(3) != 9 {
			t.Fatal("lost the last instant of drain")
		}
		time.Sleep(1)
		if l.readbackQueueLimit(3) != readbackRegular || l.readbackSpare.Load() != spare {
			t.Fatal("partial drain renewed the reserve")
		}
	})
}

// The 4K144 traces record the first eviction and worker times per window.
// Arrival times and adjacent costs are synthetic. Exercise the receiver
// even when the decoder cannot pair any of the modern codec's pictures.
func TestSessionReadbackPressureWaves(t *testing.T) {
	const step = time.Second / 144
	for _, tc := range []struct {
		name      string
		codec     byte
		priorPair bool
		firstMS   int
		offset    time.Duration // arrival relative to the first slow Feed
		cost      []int         // microseconds by AU, held heads take 500 us
		peak      int
		recovery  bool // jittered arrivals and an earlier copy stall
	}{
		{"first replacements", 0, false, 1523, 77 * time.Millisecond, []int{24547, 0, 10898, 0, 16278, 0, 24540}, 6, false},
		{"pause after recovery", 0, true, 13724, 74 * time.Millisecond, []int{21000, 0, 5000, 4500, 12006, 34008}, 7, false},
		{"hevc 4348", proto.HEVC, false, 4348, 8 * step, []int{11500, 22322, 37855}, 8, false},
		{"hevc 10667", proto.HEVC, false, 10667, 9 * step, []int{11500, 15500, 18914, 24033}, 7, false},
		{"hevc 17465", proto.HEVC, false, 17465, 8 * step, []int{17000, 10664, 29932}, 6, false},
		{"hevc 24224", proto.HEVC, false, 24224, 9 * step, []int{11500, 13500, 23436, 22300}, 7, false},
		{"av1 no pairing", proto.AV1, false, 4348, 8 * step, []int{11500, 22322, 37855}, 8, false},
		// stall3/4: last completed worker and in-flight time at the eviction.
		{"hevc 15895", proto.HEVC, false, 15895, 44651 * time.Microsecond, []int{22375, 30241}, 7, true},
		{"av1 13666", proto.AV1, false, 13666, 9 * step, []int{13500, 15346, 23120, 13300}, 6, true},
		{"hevc 2285", proto.HEVC, false, 2285, 9 * step, []int{20000, 20477, 8455, 16500}, 6, true},
		{"av1 3048", proto.AV1, false, 3048, 9 * step, []int{20000, 20165, 19195, 7500}, 6, true},
		// Two consecutive slow deliveries from the longer stress runs.
		// Synthetic non-pairable frames make the reserve do all the work.
		{"16ms then 45ms", proto.HEVC, false, 3298, 9 * step, []int{16903, 45300}, 7, false},
		// A second wave after an early successful pair. The worker is
		// caught up again before the second slow driver call starts.
		{"second wave after pair", 0, false, 100734, 16 * step, []int{23000, 0, 6000, 0, 0, 0, 0, 0, 0, 0, 45741}, 6, false},
		// A slow drain should not evict a reference before the next
		// verified successor can take over a paired readback.
		{"layered copies", 0, false, 86739, 14 * step, []int{28600, 0, 21152, 0, 9950, 0, 20000, 0, 18000, 0, 8500}, 6, false},
		// pressure-final: last worker plus the next in-flight sample.
		// Only the two durations and eviction time are measured. Exercise
		// a partial drain across expiry with both a pair and a single.
		{"avc pair at expiry", 0, false, 10486, (44669 + 8689) * time.Microsecond, []int{44669, 12000, 7000}, 7, false},
		{"avc single at expiry", 0, false, 86861, (36501 + 31798) * time.Microsecond, []int{36501, 37395}, 8, false},
		{"35ms then 48ms overload", proto.HEVC, false, 75284, 12 * step, []int{35199, 48384}, 9, false},
	} {
		for _, pressure := range []bool{true, false} {
			name := tc.name + "/auto"
			if !pressure {
				if tc.codec != 0 {
					continue
				}
				name = tc.name + "/forced"
			}
			t.Run(name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					l, s := sharedTestLink(), readbackServer()
					defer l.gapTimer.Stop()
					l.pressureReadback.Store(pressure)
					l.presenter.allowGPU = pressure
					l.codecMask = tc.codec
					plan := readbackBudget(l.started, s.FPS)
					q := make(chan sessionAccessUnit, l.queueCapacity(s.FPS))
					const before = 144
					start := time.Duration(tc.firstMS)*time.Millisecond - tc.offset
					frames := readbackBurst(65400, "I"+strings.Repeat("P", before+48)+"Z")
					var maxWait time.Duration
					var decoded, merges, rejected int
					done := make(chan struct{})
					go func() {
						defer close(done)
						var order desktopcore.Order
						var requests liveKeyframeBudget
						feed := func(u sessionAccessUnit, part readbackPart) error {
							_, key, _ := proto.UnpackVideo(u.data)
							if ok, _ := order.Accept(u.id, key); !ok {
								rejected++
								return nil
							}
							maxWait = max(maxWait, time.Since(u.queuedAt))
							n := int(u.id-frames[0].id) - before
							us := 4800
							if n >= 0 && n < len(tc.cost) && tc.cost[n] > 0 {
								us = tc.cost[n]
							} else if n == -1 && tc.firstMS == 10486 {
								us = 19000 // output before the next arrival, too slow to renew the spike
							} else if n == -100 && tc.priorPair {
								us = 21000 // an earlier verified pair, then ample quiet time
							} else if n == -16 && tc.recovery {
								us = 21000 // catch up, but less than 200 ms before the next stall
							}
							result, outputs := media.ReadbackPlain, uint64(1)
							switch part {
							case readHead:
								result, outputs, us = media.ReadbackHeld, 0, 500
								if tc.firstMS == 10486 && n == 1 {
									us = tc.cost[n] // still in flight 8689 us after dispatch
								}
							case readNext:
								result = media.ReadbackReplaced
							}
							time.Sleep(time.Duration(us) * time.Microsecond)
							if outputs != 0 {
								requests.pictures++
							}
							merge := plan.completed(l, s, part, result, outputs, u.queuedAt, time.Now(), requests.pictures >= fastRecoveryPictures, len(q))
							if merge == pressureMerge {
								merges++
							}
							decoded += int(outputs)
							return nil
						}
						for u := range q {
							var err error
							if tc.codec == 0 {
								err = plan.dispatch(time.Now(), u, q, requests, tc.codec, feed)
							} else {
								err = feed(u, readNormally)
							}
							if err != nil {
								t.Error(err)
								return
							}
						}
					}()
					i, peak := 0, 0
					var first time.Duration
					err := l.readVideo(t.Context(), func(context.Context) ([]byte, error) {
						peak = max(peak, len(q))
						if l.queueDrops.Load() != 0 && first == 0 {
							first = time.Since(l.started)
						}
						if i == len(frames) {
							return nil, io.EOF
						}
						n := i - before
						at := time.Duration(n) * step
						switch {
						case tc.firstMS == 10486 && n < 0:
							at -= 2 * step // leave room for the preceding 19 ms read
						case tc.firstMS == 10486 && n >= 6 && n <= 9:
							at = [...]time.Duration{45000, 49000, 53358, 56000}[n-6] * time.Microsecond
						case tc.firstMS == 86861 && n >= 1 && n <= 10:
							at = [...]time.Duration{17117, 28000, 41000, 48000, 58000, 63000, 68299, 71000, 73000, 76000}[n-1] * time.Microsecond
						case tc.recovery && n < 0:
							at += [...]time.Duration{0, 0, 2, -1, 3, -2}[-n%6] * time.Millisecond
						case tc.firstMS == 15895 && (n == 7 || n == 8):
							at = tc.offset + time.Duration(n-7)*step
						case tc.firstMS == 3048 && n == 8:
							at = 60 * time.Millisecond
						case n == 12 && (tc.firstMS == 1523 || tc.firstMS == 13724):
							at = 77 * time.Millisecond
						case n == 11 && tc.priorPair:
							at = 74 * time.Millisecond
						}
						time.Sleep(time.Until(l.started.Add(start + at)))
						u := frames[i]
						u.data = proto.PackVideo(tc.codec, i == 0, u.data)
						i++
						return liveTestFragment(u.id, 0, 1, u.data), nil
					}, q)
					close(q)
					<-done
					if !errors.Is(err, io.EOF) {
						t.Fatal(err)
					}
					drops := l.receiver.TakePressureDrops()
					t.Logf("first=%v drops=%d peak=%d rejected=%d merges=%d maxWait=%v", first, drops, peak, rejected, merges, maxWait)
					if tc.firstMS == 75284 {
						// At a fixed 144 Hz the eleventh arrival exceeds all
						// nine slots, even after the first delivery. Recover
						// rather than letting a second stall grow the FIFO.
						if peak != tc.peak || drops == 0 || rejected == 0 || first != start+11*step {
							t.Fatal("overload was not bounded at the physical limit")
						}
						return
					}
					if !pressure {
						wantDrops := tc.peak - readbackRegular
						if tc.firstMS == 100734 {
							// The 45 ms call also crosses the forced worker's
							// 40 ms deadline, shrinking the active FIFO to 3.
							wantDrops = tc.peak - liveQueueDepth
						}
						if first != time.Duration(tc.firstMS)*time.Millisecond || int(drops) != wantDrops || peak != readbackRegular {
							t.Fatal("forced mode borrowed the automatic reserve")
						}
						return
					}
					if drops != 0 || rejected != 0 || decoded+merges != len(frames) || (merges != 0) != (tc.codec == 0) ||
						peak != tc.peak || maxWait >= readbackSpike {
						t.Fatal("bounded copy wave broke the reference chain or delayed the tail")
					}
				})
			})
		}
	}
}
