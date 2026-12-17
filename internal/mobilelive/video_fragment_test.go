package mobilelive

import (
	"bytes"
	"testing"
	"testing/synctest"
	"time"

	"opengv/internal/desktopcore"
	"opengv/internal/proto"
)

// Inside synctest the real readers block again after each batch. This gives
// the codec a chance to drain every AU without racing the watchdog or polling.
func readFragments(t *testing.T, s *Session, l *scriptLink) func(...[]byte) {
	t.Helper()
	done := startReader(t, s)
	t.Cleanup(func() { joinReader(t, s, done) })
	return func(packets ...[]byte) {
		for _, p := range packets {
			l.video <- p
		}
		synctest.Wait()
	}
}

func TestVideoPartialFragmentsDoNotWaitForWire(t *testing.T) {
	s, l := openScript(t, join(sps, pps))
	l.video = make(chan []byte)
	done := startReader(t, s)
	defer joinReader(t, s, done)

	// Simulate a control write stalled on wire. Each unbuffered read proves
	// the preceding fragment reached the assembler without waiting for it.
	func() {
		s.wire.Lock()
		defer s.wire.Unlock()
		timeout := time.NewTimer(time.Second)
		defer timeout.Stop()
		for i := range idr {
			select {
			case l.video <- wireFrame(7, i, len(idr), idr[i:i+1]):
			case <-timeout.C:
				t.Fatalf("video reader blocked on wire before fragment %d", i)
			}
		}
	}()
	confirm(t, s, issued(t, s))
}

func TestVideoSupersededFragment(t *testing.T) {
	for _, tc := range []struct {
		name string
		open func(*testing.T) (*Session, *scriptLink)
	}{
		{"LAN", openClipboardLAN},
		{"account", func(t *testing.T) (*Session, *scriptLink) { return openScript(t, nil) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, l := tc.open(t)
				push := readFragments(t, s, l)
				push(wireFrame(100, 0, 1, join(sps, pps, idr)))
				first := s.NextFrame()
				confirm(t, s, first)
				push(wireFrame(101, 0, 2, dep[:2]), wireFrame(102, 0, 1, idr))
				key := s.NextFrame()
				if key == nil || !key.Key || key.Epoch != first.Epoch || !bytes.Equal(key.Data, idr) {
					t.Fatal("missing replacement IDR 102")
				}
				confirm(t, s, key)
				if !s.SetInput(key.Epoch, true) || !s.Input(key.Epoch, "key", 65, 1) {
					t.Fatal("could not hold key after presentation")
				}
				l.event(t, proto.InputEvent{Type: proto.InKey, P1: 65, P3: 1})
				for id := uint16(103); id <= 110; id++ {
					push(wireFrame(id, 0, 1, dep))
					if err := s.check(time.Now()); err != nil {
						t.Fatal(err)
					}
					f, st := s.NextFrame(), s.State()
					if f == nil || f.Key || f.Epoch != key.Epoch || !bytes.Equal(f.Data, dep) ||
						!st.Presented || !st.InputEnabled || len(l.sent) != 0 {
						t.Fatalf("P %d after IDR 102: frame=%v epoch=%d (want %d) presented=%t input=%t control writes=%d",
							id, f, st.Epoch, key.Epoch, st.Presented, st.InputEnabled, len(l.sent))
					}
					confirm(t, s, f)
				}
				if !s.Input(key.Epoch, "key", 65, 0) {
					t.Fatal("held key was lost")
				}
				l.event(t, proto.InputEvent{Type: proto.InKey, P1: 65})
			})
		})
	}
}

func TestVideoFragmentLossAfterIDR(t *testing.T) {
	for _, fault := range []string{"gap", "bad-header", "count-change", "invalid-IDR", "window", "bytes", "queue"} {
		t.Run(fault, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, l := openScript(t, join(sps, pps))
				push := readFragments(t, s, l)
				push(wireFrame(101, 0, 2, dep[:2]), wireFrame(102, 0, 1, idr))
				key := s.NextFrame()
				confirm(t, s, key)
				switch fault {
				case "gap":
					push(wireFrame(104, 0, 1, dep))
				case "bad-header":
					push(wireFrame(101, 2, 2, dep)) // malformed even on a retired ID
				case "count-change":
					push(wireFrame(103, 0, 2, dep[:2]), wireFrame(103, 1, 3, dep[2:]))
				case "invalid-IDR":
					push(wireFrame(103, 0, 1, header("0000016580"))) // truncated slice
				case "window":
					push(wireFrame(103, 0, 2, dep[:2]), wireFrame(112, 0, 2, dep[:2]))
				case "bytes":
					body := make([]byte, proto.VideoMTU)
					for i := range desktopcore.MaxFragments - 1 {
						l.video <- wireFrame(103, i, desktopcore.MaxFragments, body)
					}
					push(wireFrame(104, 0, 3, body), wireFrame(101, 1, 2, dep[2:]))
					if !s.State().Presented {
						t.Fatal("late fragment caused pressure at exact byte cap")
					}
					push(wireFrame(104, 1, 3, body))
				case "queue":
					for i := range maxFrames + 1 {
						l.video <- wireFrame(uint16(103+i), 0, 1, dep)
					}
					synctest.Wait()
				}
				if st := s.State(); st.Epoch != key.Epoch+1 || st.Presented || s.NextFrame() != nil {
					t.Fatalf("expected one recovery, got %+v", st)
				}
				if err := s.check(time.Now()); err != nil {
					t.Fatal(err)
				}
				l.expect(t, proto.CtrlKeyframe)
				push(wireFrame(113, 0, 1, dep), wireFrame(114, 0, 1, idr))
				f := s.NextFrame()
				if f == nil || !f.Key || f.Epoch != key.Epoch+1 {
					t.Fatalf("failed to resume at fresh key: %v", f)
				}
				confirm(t, s, f)
			})
		})
	}
}

func TestVideoSwitchFragmentBoundary(t *testing.T) {
	for _, order := range []string{"receipt-first", "replay-first", "eviction-first", "concurrent"} {
		t.Run(order, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, l := openScript(t, nil)
				push := readFragments(t, s, l)
				key := join(sps, pps, idr)
				l.host(proto.CtrlPeerInfo, proto.Blob([]byte(`{"displaySwitchV1":true}`)))
				push(wireFrame(65533, 0, 1, key))
				old := s.NextFrame()
				confirm(t, s, old)
				if !s.SwitchDisplay(old.Epoch, 0) {
					t.Fatal("switch failed")
				}
				req, err := proto.ParseDisplaySwitchRequest(l.expect(t, proto.CtrlDisplaySwitch))
				if err != nil {
					t.Fatal(err)
				}
				reply := proto.DisplaySwitchResult{ID: req.ID, Index: 0, Status: proto.DisplaySwitchApplied, Width: 158, Height: 92, FirstFrame: 0}
				// The old partial and the *next* partial straddle the wrapped IDR.
				push(wireFrame(65535, 0, 2, dep[:2]), wireFrame(0, 0, 2, key[:3]), wireFrame(1, 0, 2, dep[:2]))
				edge := wireFrame(8, 0, 2, dep[:2]) // would evict 65535 even without a complete AU
				if order == "receipt-first" {
					l.host(proto.CtrlDisplaySwitched, reply.Marshal())
					synctest.Wait()
				}
				push(wireFrame(0, 1, 2, key[3:]))
				if order != "receipt-first" {
					if s.NextFrame() != nil {
						t.Fatal("early key escaped before receipt")
					}
					if order == "eviction-first" {
						push(edge)
					}
					l.host(proto.CtrlDisplaySwitched, reply.Marshal())
					if order == "concurrent" {
						l.video <- edge
					}
					synctest.Wait()
				}
				f := s.NextFrame()
				if f == nil || !f.Key || f.Epoch != old.Epoch+1 || s.State().Presented {
					t.Fatalf("missing switch key or extra recovery: frame=%v state=%+v", f, s.State())
				}
				confirm(t, s, f) // clears s.pending before the next video read
				if order == "receipt-first" || order == "replay-first" {
					// Both a late tail and a previously unseen old head must stay retired.
					push(wireFrame(65535, 1, 2, dep[2:]), wireFrame(65534, 0, 2, dep[:2]), edge)
				}
				for id := uint16(1); id <= 8; id++ {
					if id == 1 || id == 8 {
						push(wireFrame(id, 1, 2, dep[2:]))
					} else {
						push(wireFrame(id, 0, 1, dep))
					}
					delta := s.NextFrame()
					if delta == nil || delta.Key || delta.Epoch != f.Epoch || s.State().ActiveDisplay != 0 {
						t.Fatalf("lost switched chain at %d: frame=%v state=%+v", id, delta, s.State())
					}
					confirm(t, s, delta)
				}
			})
		})
	}
}

func TestVideoSwitchLastReplayedIDR(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, l := openScript(t, nil)
		push := readFragments(t, s, l)
		req, old := beginSwitch(t, s, l, 100)

		// The receipt boundary (101) cannot retire 102. Only the second
		// accepted key (103) supersedes it, even with 104 already staged.
		push(wireFrame(101, 0, 1, join(sps, pps, idr)), wireFrame(102, 0, 2, dep[:2]),
			wireFrame(103, 0, 1, idr), wireFrame(104, 0, 1, dep))
		l.host(proto.CtrlDisplaySwitched, (proto.DisplaySwitchResult{
			ID: req.ID, Index: 0, Status: proto.DisplaySwitchApplied,
			Width: 158, Height: 92, FirstFrame: 101,
		}).Marshal())
		synctest.Wait()
		for i, key := range []bool{true, true, false} {
			f := s.NextFrame()
			if f == nil || f.Key != key || f.Epoch != old.Epoch+1 {
				t.Fatalf("replayed frame %d = %v", i, f)
			}
			confirm(t, s, f)
		}

		// The very first Push after replay would evict frame 102.
		push(wireFrame(111, 0, 2, dep[:2]), wireFrame(105, 0, 1, dep))
		delta := s.NextFrame()
		if delta == nil || delta.Key || delta.Epoch != old.Epoch+1 || !s.State().Presented {
			t.Fatalf("old partial caused recovery: frame=%v state=%+v", delta, s.State())
		}
		confirm(t, s, delta)
	})
}
