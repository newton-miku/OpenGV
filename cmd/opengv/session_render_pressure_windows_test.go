package main

import (
	"testing"
	"testing/synctest"
	"time"

	"opengv/internal/media"
)

func TestSessionReadbackPressureHandoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, s := sharedTestLink(), readbackServer()
		defer l.gapTimer.Stop()
		l.started = time.Now()
		plan := readbackBudget(l.started, s.FPS)
		offer := func() {
			plan.completed(l, s, readNormally, media.ReadbackPlain, 1, time.Time{}, time.Now(), true, 0)
		}
		check := func(want int) {
			t.Helper()
			if got := l.readbackQueueLimit(5); got != want {
				t.Fatalf("after %v got %d slots, want %d", time.Since(l.started), got, want)
			}
		}
		time.Sleep(300 * time.Millisecond)
		offer()
		check(readbackRegular)
		l.clearReadbackRoom()
		l.pressureReadback.Store(true)
		check(liveQueueDepth)
		offer()
		check(readbackHandoff)
		time.Sleep(readbackProgress - 1)
		check(readbackHandoff)
		time.Sleep(1)
		check(liveQueueDepth)
		time.Sleep(time.Second - time.Since(l.started) - 1)
		offer()
		check(readbackHandoff)
		time.Sleep(1)
		check(readbackRegular)
		offer()
		check(readbackRegular)
		l.presenter.minimized = true
		offer()
		check(liveQueueDepth)
	})
}

// Use the actual shared delivery checks, not a simulated clock tick
// without output. Starvation must require continuous, visible production.
func TestSessionReadbackPressureEvidence(t *testing.T) {
	for _, test := range []string{"stopped", "one drawn", "two drawn", "healthy", "minimized", "stale", "lost access", "switch", "wrong FPS", "pending", "unshared", "import failure", "underfed", "backlog", "idle gap", "reverse clock", "no clock", "slow feed", "locked"} {
		t.Run(test, func(t *testing.T) {
			l, s := sharedTestLink(), readbackServer()
			defer l.gapTimer.Stop()
			p := l.newSharedQueuePlan(s, true)
			v := l.presenter
			v.displayRequests = make(chan int, 1)
			var triggered bool
			now := l.started
			for i := 0; i < 41; i++ {
				now = now.Add(p.period)
				fresh, delay, queued := true, time.Millisecond, 0
				if test == "healthy" && i%3 == 0 {
					v.drawn.Add(1)
				}
				if test == "underfed" {
					now = now.Add(2 * p.period)
				}
				if i == 20 {
					switch test {
					case "one drawn":
						v.drawn.Add(1)
					case "two drawn":
						v.drawn.Add(2)
					case "minimized":
						v.minimized = true
					case "lost access":
						v.model.quality.authorized = false
					case "switch":
						v.model.displayBusy = true
					case "wrong FPS":
						v.model.quality.appliedFPS = 60
					case "pending":
						v.displayRequests <- 1
					case "unshared":
						fresh = false
					case "import failure":
						v.fallbackGPU.Store(true)
					case "backlog":
						queued = 2
					case "idle gap":
						now = now.Add(time.Second)
					case "slow feed":
						delay = 100 * time.Millisecond
					case "locked":
						v.mu.Lock()
					}
				}
				arrival := now
				if i == 20 {
					switch test {
					case "reverse clock":
						arrival = now.Add(-2 * p.period)
					case "stale":
						arrival = now.Add(-sharedQueueLease)
					case "no clock":
						arrival = time.Time{}
					}
				}
				p.completed(l, s, now, delay, queued, fresh)
				if i == 20 && test == "locked" {
					v.mu.Unlock()
				}
				if p.starved(l, arrival, queued) {
					if i < 29 {
						t.Fatalf("triggered after only %d periods", i)
					}
					triggered = true
					break
				}
				v.minimized, v.model.displayBusy, v.model.quality.authorized = false, false, true
				v.fallbackGPU.Store(false)
				v.model.quality.appliedFPS = 0
				if len(v.displayRequests) != 0 {
					<-v.displayRequests
				}
			}
			if triggered != (test == "stopped" || test == "one drawn") {
				t.Fatalf("unexpected decision %v", triggered)
			}
		})
	}
}

func TestSessionReadbackPressureRespectsSettings(t *testing.T) {
	l, s := sharedTestLink(), readbackServer()
	defer l.gapTimer.Stop()
	l.pressureReadback.Store(true)
	if !l.checkReadbackSettings(s) {
		t.Fatal("stable visible session rejected")
	}
	for _, end := range []func(*livePresenter){
		func(p *livePresenter) { p.closed = true },
		func(p *livePresenter) { p.minimized = true },
		func(p *livePresenter) { p.model.quality.authorized = false },
		func(p *livePresenter) { p.fallbackGPU.Store(true) },
		func(p *livePresenter) { p.model.displayBusy = true },
	} {
		l.presenter = &livePresenter{allowGPU: true}
		l.presenter.model.quality.authorized = true
		l.readbackUntil.Store(100)
		l.readbackSpare.Store(200)
		end(l.presenter)
		if l.checkReadbackSettings(s) || l.readbackUntil.Load() != 0 || l.readbackSpare.Load() != 0 {
			t.Fatal("pressure allowance survived an invalid session")
		}
	}
}
