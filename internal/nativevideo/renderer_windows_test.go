package nativevideo

import (
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/sys/windows"
)

// Each letter names a distinct submitted picture. Only the worker touches the
// surface. Release can run on the submitter, so each picture has its own log.
// With retries in flight, inspect timestamps after Close instead of reading
// the worker's state between two timer firings.
type fakeSurface struct {
	t             *testing.T
	thread        uint32
	opens, closes int
	openErr       error
	steps         []drawStep
	attempts      string
	start         time.Time
	times         []time.Duration
	last          layout
	sequence      [256]uint64
	events        [256][]string
	failure       error
}

// Import can fail before Draw. Present can fail after the OnDrawn callback.
type drawStep struct {
	wait                  <-chan struct{}
	importErr, presentErr error
}

func testRenderer(t *testing.T, steps ...drawStep) (*Renderer, *fakeSurface) {
	s := &fakeSurface{t: t, steps: steps, start: time.Now()}
	r := startRenderer(func() (surface, error) {
		s.checkThread()
		s.opens++
		if err := s.openErr; err != nil {
			s.openErr = nil
			return nil, err
		}
		return s, nil
	})
	t.Cleanup(r.Close)
	return r, s
}

func (s *fakeSurface) checkThread() {
	s.t.Helper()
	id := windows.GetCurrentThreadId()
	if s.thread == 0 {
		s.thread = id
	} else if s.thread != id {
		s.t.Errorf("render worker changed OS threads from %d to %d", s.thread, id)
	}
}

func (s *fakeSurface) close() {
	s.checkThread()
	s.closes++
}

func (s *fakeSurface) draw(f Frame, top int) error {
	s.checkThread()
	id := byte(f.TextureID)
	if f.RGBA != nil {
		id = f.RGBA[0]
	}
	s.attempts += string(id)
	s.times = append(s.times, time.Since(s.start))
	s.last = layout{top, f.Scale, f.DPI}
	if prev := s.sequence[id]; f.sequence == 0 || prev != 0 && prev != f.sequence {
		s.t.Errorf("picture %c: sequence %d, previous %d", id, f.sequence, prev)
	}
	s.sequence[id] = f.sequence
	var step drawStep
	if len(s.steps) != 0 {
		step, s.steps = s.steps[0], s.steps[1:]
	}
	if step.wait != nil {
		<-step.wait
	}
	if step.importErr != nil {
		return step.importErr
	}
	if f.OnDrawn != nil {
		f.OnDrawn()
	}
	return step.presentErr
}

func (s *fakeSurface) frame(id byte) Frame {
	record := func(event string) { s.events[id] = append(s.events[id], event) }
	return Frame{
		Width: 1, Height: 1, RGBA: []byte{id, 0, 0, 255},
		OnDrawn:     func() { s.checkThread(); record("drawn") },
		OnPresented: func() { s.checkThread(); record("presented") },
		OnFailure: func(err error) {
			s.checkThread()
			s.failure = err
			record("failed")
		},
		Release: func() { record("released") },
	}
}

func (s *fakeSurface) wantEvents(id byte, want ...string) {
	s.t.Helper()
	if got := s.events[id]; !slices.Equal(got, want) {
		s.t.Errorf("picture %c: callbacks %v, want %v", id, got, want)
	}
}

func (s *fakeSurface) wantSurface(draws string, opens, closes int) {
	s.t.Helper()
	if s.attempts != draws || s.opens != opens || s.closes != closes {
		s.t.Errorf("draws %q, opens %d, closes %d; want %q, %d, %d",
			s.attempts, s.opens, s.closes, draws, opens, closes)
	}
}

// Park the first draw until the test has queued all competing work. Always
// unblock it before cleanup calls Close, even if an assertion failed.
func blockedRenderer(t *testing.T) (*Renderer, *fakeSurface, func()) {
	gate := make(chan struct{})
	r, s := testRenderer(t, drawStep{wait: gate})
	resume := sync.OnceFunc(func() { close(gate) })
	t.Cleanup(resume)
	r.Submit(s.frame('A'))
	synctest.Wait()
	if s.attempts != "A" {
		t.Fatalf("first draw did not start: %q", s.attempts)
	}
	return r, s, resume
}

func TestRendererCoalescesWhileDrawing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, s, resume := blockedRenderer(t)
		r.Submit(s.frame('B'))
		r.Submit(s.frame('C'))
		s.wantEvents('B', "released")
		s.wantEvents('A')
		s.wantEvents('C')
		r.Redraw()
		r.SetLayout(42, Original, 1.5)
		r.Schedule(func() bool {
			t.Error("superseded mailbox drain ran")
			return false
		})
		r.Schedule(func() bool {
			s.checkThread()
			return r.Submit(s.frame('D'))
		})
		resume()
		synctest.Wait()
		r.Close()
		s.wantSurface("AD", 1, 1)
		if s.last != (layout{42, Original, 1.5}) || s.sequence['A'] == s.sequence['D'] {
			t.Errorf("last layout %+v, sequences A=%d D=%d", s.last, s.sequence['A'], s.sequence['D'])
		}
		s.wantEvents('A', "drawn", "presented", "released")
		s.wantEvents('B', "released")
		s.wantEvents('C', "released")
		s.wantEvents('D', "drawn", "presented", "released")
	})
}

func TestRendererCloseWaitsForDraw(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, s, resume := blockedRenderer(t)
		r.Submit(s.frame('B'))
		bad := s.frame('C')
		bad.RGBA = bad.RGBA[:3]
		if r.Submit(bad) {
			t.Fatal("accepted truncated frame")
		}
		s.wantEvents('C', "released")
		r.Schedule(func() bool {
			t.Error("queued drain ran after close")
			return false
		})
		done := make(chan struct{}, 2)
		for range 2 {
			go func() {
				r.Close()
				done <- struct{}{}
			}()
		}
		synctest.Wait()
		if len(done) != 0 || s.closes != 0 {
			t.Fatal("Close returned or detached the surface during draw")
		}
		s.wantEvents('A')
		if r.Submit(s.frame('D')) {
			t.Fatal("accepted frame while closing")
		}
		s.wantEvents('D', "released")
		resume()
		<-done
		<-done
		s.wantSurface("A", 1, 1)
		s.wantEvents('A', "drawn", "presented", "released")
		for _, id := range []byte("BCD") {
			s.wantEvents(id, "released")
		}
	})
}

func TestRendererConcurrentSubmitClearAndClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, s := testRenderer(t)
		r.SetMinimized(true)
		r.Submit(s.frame('A'))
		start := make(chan struct{})
		for id := byte('B'); id <= 'Z'; id++ {
			go func() {
				<-start
				r.Submit(s.frame(id))
			}()
		}
		go func() { <-start; r.Clear() }()
		go func() { <-start; r.Close() }()
		close(start)
		synctest.Wait()
		// Any ordering is legal. Every picture, even one rejected by Close,
		// transfers ownership, and none should open a surface while minimized.
		s.wantSurface("", 0, 0)
		for id := byte('A'); id <= 'Z'; id++ {
			s.wantEvents(id, "released")
		}
	})
}

func TestRendererMinimizeAndRestore(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, s := testRenderer(t)
		r.SetMinimized(true)
		r.Submit(s.frame('A'))
		r.Submit(s.frame('B'))
		r.SetLayout(12, Cover, 2)
		r.Redraw()
		drained := false
		r.Schedule(func() bool {
			s.checkThread()
			drained = true
			return false
		})
		synctest.Wait()
		if !drained || s.opens != 0 {
			t.Fatalf("minimized: drained %t, opens %d", drained, s.opens)
		}
		s.wantEvents('A', "released")
		s.wantEvents('B')
		r.SetMinimized(false)
		synctest.Wait()
		if s.attempts != "B" || s.last != (layout{12, Cover, 2}) {
			t.Fatalf("restore: draws %q, layout %+v", s.attempts, s.last)
		}
		// Restore with no new frame must repaint the same picture once.
		r.SetMinimized(true)
		r.SetLayout(-1, Scale(255), 0)
		r.Redraw()
		synctest.Wait()
		if s.attempts != "B" {
			t.Fatalf("repaint while minimized: %q", s.attempts)
		}
		r.SetMinimized(false)
		synctest.Wait()
		r.SetLayout(0, Contain, 1) // unchanged after normalization
		synctest.Wait()
		r.Close()
		if s.attempts != "BB" || s.last != (layout{0, Contain, 1}) {
			t.Fatalf("restore: draws %q, layout %+v", s.attempts, s.last)
		}
		s.wantEvents('B', "drawn", "presented", "released")
	})
}

func TestRendererClearDuringDrawAndMinimize(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, s, resume := blockedRenderer(t)
		r.Submit(s.frame('B'))
		r.Clear()
		s.wantEvents('A')
		s.wantEvents('B', "released")
		// A submit after Clear belongs to the new stream, even when the
		// worker sees both operations in a single wake.
		r.Submit(s.frame('C'))
		resume()
		synctest.Wait()
		s.wantSurface("AC", 2, 1)
		s.wantEvents('A', "drawn", "presented", "released")
		s.wantEvents('C', "drawn", "presented")
		r.SetMinimized(true)
		r.Submit(s.frame('D'))
		r.Clear()
		r.Clear()
		synctest.Wait()
		s.wantSurface("AC", 2, 2)
		s.wantEvents('C', "drawn", "presented", "released")
		s.wantEvents('D', "released")
		r.SetMinimized(false)
		r.Redraw()
		synctest.Wait()
		r.Close()
		s.wantSurface("AC", 2, 2)
	})
}

func TestRendererRetryAndRedraw(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, s := testRenderer(t,
			drawStep{importErr: fmt.Errorf("mutex: %w", ErrBusy)},
			drawStep{presentErr: ErrBusy},
			drawStep{presentErr: ErrOccluded},
		)
		// Submit from a mailbox drain leaves a redundant wake. Neither that
		// wake nor a model notification should trigger or cancel a timed retry.
		r.Schedule(func() bool {
			s.checkThread()
			return r.Submit(s.frame('A'))
		})
		synctest.Sleep(10 * time.Millisecond)
		r.Schedule(func() bool { return false })
		synctest.Sleep(120 * time.Millisecond)
		r.Redraw()
		synctest.Wait()
		r.Close()
		const ms = time.Millisecond
		if want := []time.Duration{0, ms, 2 * ms, 127 * ms, 130 * ms}; !slices.Equal(s.times, want) {
			t.Errorf("draw times %v, want %v", s.times, want)
		}
		s.wantSurface("AAAAA", 1, 1)
		s.wantEvents('A', "drawn", "presented", "released")
	})
}

func TestRendererDeviceRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		lost := errors.New("device removed")
		r, s := testRenderer(t, drawStep{presentErr: lost})
		s.openErr = lost
		r.Submit(s.frame('A'))
		synctest.Sleep(time.Second)
		r.Close()
		if want := []time.Duration{20 * time.Millisecond, 60 * time.Millisecond}; !slices.Equal(s.times, want) {
			t.Errorf("draw times %v, want %v", s.times, want)
		}
		s.wantSurface("AA", 3, 2)
		s.wantEvents('A', "drawn", "presented", "released")
	})
}

func TestRendererDeviceRecoveryUnderLoad(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const ms = time.Millisecond
		lost := drawStep{presentErr: errors.New("device removed")}
		r, s := testRenderer(t, lost, lost)
		r.Submit(s.frame('A'))
		synctest.Sleep(5 * ms)
		r.Redraw()
		synctest.Sleep(5 * ms)
		r.Schedule(func() bool { return r.Submit(s.frame('B')) })
		synctest.Sleep(15 * ms)
		r.Submit(s.frame('C'))
		synctest.Sleep(5 * ms)
		r.SetLayout(9, Cover, 2)
		r.Submit(s.frame('D'))
		synctest.Sleep(40 * ms)
		r.Close()

		// New frames replace pending work, but cannot make a lost device
		// ready sooner or use up both retries before the first deadline.
		if want := []time.Duration{0, 20 * ms, 60 * ms}; !slices.Equal(s.times, want) {
			t.Errorf("draw times %v, want %v", s.times, want)
		}
		s.wantSurface("ABD", 3, 3)
		if s.last != (layout{9, Cover, 2}) {
			t.Errorf("recovered with stale layout %+v", s.last)
		}
		s.wantEvents('A', "drawn", "released")
		s.wantEvents('B', "drawn", "released")
		s.wantEvents('C', "released")
		s.wantEvents('D', "drawn", "presented", "released")
	})
}

func TestRendererInterruptDeviceRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const ms = time.Millisecond
		lost := drawStep{importErr: errors.New("device removed")}
		r, s := testRenderer(t, lost, drawStep{}, lost)
		r.Submit(s.frame('A'))
		synctest.Sleep(ms)
		r.Submit(s.frame('B'))
		synctest.Wait()
		r.Clear()
		synctest.Wait()
		s.wantEvents('A', "released")
		s.wantEvents('B', "released")

		// The new stream starts immediately. The old timer must not repaint it.
		r.Submit(s.frame('C'))
		synctest.Sleep(25 * ms)
		r.Submit(s.frame('D'))
		synctest.Sleep(ms)
		r.Submit(s.frame('E'))
		synctest.Wait()
		r.Close()
		s.wantSurface("ACD", 2, 2)
		if want := []time.Duration{0, ms, 26 * ms}; !slices.Equal(s.times, want) {
			t.Errorf("draw times %v, want %v", s.times, want)
		}
		s.wantEvents('C', "drawn", "presented", "released")
		s.wantEvents('D', "released")
		s.wantEvents('E', "released")
	})
}

func TestRendererRecoveryAfterTerminalFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		lost := drawStep{presentErr: errors.New("device removed")}
		r, s := testRenderer(t, lost, lost, lost, lost)
		f := s.frame('A')
		fail := f.OnFailure
		f.OnFailure = func(err error) {
			fail(err)
			r.Submit(s.frame('B')) // fallback must get its own recovery budget
		}
		r.Submit(f)
		synctest.Sleep(time.Second)
		r.Close()
		s.wantSurface("AAABB", 5, 5)
		s.wantEvents('A', "drawn", "failed", "released")
		s.wantEvents('B', "drawn", "presented", "released")
	})
}

func TestRendererRetrySuperseded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, s := testRenderer(t, drawStep{presentErr: ErrOccluded}, drawStep{importErr: ErrBusy})
		r.Submit(s.frame('A'))
		synctest.Wait()
		r.Submit(s.frame('B')) // replaces A immediately, without waiting 125 ms
		synctest.Wait()
		r.Clear() // cancels B's retry
		synctest.Sleep(time.Second)
		r.Submit(s.frame('C'))
		synctest.Sleep(time.Second)
		r.Close()
		s.wantSurface("ABC", 2, 2)
		if !slices.Equal(s.times, []time.Duration{0, 0, time.Second}) {
			t.Errorf("draw times %v, want A and B at 0 and C at 1s", s.times)
		}
		s.wantEvents('A', "drawn", "released")
		s.wantEvents('B', "released")
		s.wantEvents('C', "drawn", "presented", "released")
	})
}

func TestRendererRecoveryExhausted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		lost := errors.New("device removed")
		fail := drawStep{presentErr: lost}
		r, s := testRenderer(t, fail, fail, fail)
		r.Submit(s.frame('A'))
		synctest.Sleep(time.Second)
		r.Redraw() // terminal failure must drop the active image
		synctest.Wait()
		r.Close()
		s.wantSurface("AAA", 3, 3)
		if !errors.Is(s.failure, lost) {
			t.Errorf("failure %v, want %v", s.failure, lost)
		}
		s.wantEvents('A', "drawn", "failed", "released")
	})
}

func TestRendererSharedFailureAndFallback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// A private pipe substitutes for an owned NT handle. Check its peer
		// after release rather than probing a possibly recycled handle value.
		var reader, writer windows.Handle
		if err := windows.CreatePipe(&reader, &writer, nil, 0); err != nil {
			t.Fatal(err)
		}
		defer windows.CloseHandle(writer)
		badHandle := fmt.Errorf("import: %w", ErrShared)
		r, s := testRenderer(t, drawStep{importErr: badHandle})
		f := s.frame('A')
		f.Handle, f.TextureID, f.RGBA = uintptr(reader), 'A', nil
		fail := f.OnFailure
		f.OnFailure = func(err error) {
			fail(err)
			r.Submit(s.frame('B')) // a failure callback may submit CPU fallback
		}
		r.Submit(f)
		synctest.Wait()
		r.Close()
		s.wantSurface("AB", 1, 1)
		if s.failure != badHandle {
			t.Errorf("failure %v, want %v", s.failure, badHandle)
		}
		s.wantEvents('A', "failed", "released")
		s.wantEvents('B', "drawn", "presented", "released")
		var n uint32
		err := windows.WriteFile(writer, []byte{1}, &n, nil)
		if err != windows.ERROR_BROKEN_PIPE && err != windows.ERROR_NO_DATA {
			t.Errorf("expected a closed pipe reader, write returned %v", err)
		}
	})
}
