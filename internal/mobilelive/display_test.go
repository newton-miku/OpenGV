package mobilelive

import (
	"bytes"
	"context"
	"testing"
	"time"

	"opengv/internal/proto"
)

// Run the production readers over the scripted control channel; tests choose
// when independently scheduled announcements, AUs, and receipts arrive.
func startReader(t *testing.T, s *Session) <-chan error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- s.Run(context.Background()) }()
	return done
}

func joinReader(t *testing.T, s *Session, done <-chan error) {
	t.Helper()
	s.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("media readers outlived session teardown")
	}
}

func issued(t *testing.T, s *Session) *Frame {
	t.Helper()
	var frame *Frame
	waitFor(t, func() bool { frame = s.NextFrame(); return frame != nil })
	return frame
}

func beginSwitch(t *testing.T, s *Session, l *scriptLink, last uint16) (proto.DisplaySwitchRequest, *Frame) {
	t.Helper()
	feed(t, s, last, join(sps, pps, idr))
	old := issued(t, s)
	confirm(t, s, old)
	if s.SwitchDisplay(old.Epoch, 0) {
		t.Fatal("switch accepted before host advertised its capability")
	}
	l.host(proto.CtrlPeerInfo, proto.Blob([]byte(`{"displaySwitchV1":true}`)))
	waitFor(t, func() bool { return s.State().SwitchSupported })
	if s.SwitchDisplay(old.Epoch, -1) || s.SwitchDisplay(old.Epoch, 1) || s.SwitchDisplay(old.Epoch, 2) || s.SwitchDisplay(old.Epoch+1, 0) {
		t.Fatal("invalid or stale display request accepted")
	}
	if !s.SetInput(old.Epoch, true) || !s.Input(old.Epoch, "button", 1, 1) || !s.SwitchDisplay(old.Epoch, 0) {
		t.Fatal("cannot begin eligible display switch")
	}
	l.event(t, proto.InputEvent{Type: proto.InMouseBtn, P1: 1, P2: 1})
	l.event(t, proto.InputEvent{Type: proto.InMouseBtn, P1: 1}) // release precedes request on the same stream
	req, err := proto.ParseDisplaySwitchRequest(l.expect(t, proto.CtrlDisplaySwitch))
	st := s.State()
	if err != nil || req.Index != 0 || st.ActiveDisplay != 1 || st.Presented || st.InputEnabled || st.Epoch == old.Epoch || s.SwitchDisplay(st.Epoch, 0) || s.Input(old.Epoch, "button", 1, 1) {
		t.Fatalf("request or invalidation fence: %+v, %+v, %v", req, st, err)
	}
	return req, old
}

func TestAppliedSwitchStagesEarlyKeyAndWaitsForRendering(t *testing.T) {
	s, l := openScript(t, nil)
	done := startReader(t, s)
	defer joinReader(t, s, done)
	req, old := beginSwitch(t, s, l, 65534)
	newSPS := bytes.Clone(sps)
	newSPS[7]++                            // same dimensions; distinct configuration for target display
	feed(t, s, 1, dep)                     // early, out of order: must not poison the IDR at 0
	feed(t, s, 65535, join(sps, pps, idr)) // previous stream, same dimensions
	feed(t, s, 0, join(newSPS, pps, idr))
	r := proto.DisplaySwitchResult{ID: req.ID, Index: 0, Status: proto.DisplaySwitchApplied, Width: 158, Height: 92, FirstFrame: 0}
	stale := r
	stale.ID++
	if err := s.receipt(stale); err != nil || s.NextFrame() != nil || s.SetInput(s.State().Epoch, true) {
		t.Fatalf("media escaped before matching control reply: %v", err)
	}
	l.host(proto.CtrlDisplaySwitched, r.Marshal())
	f := issued(t, s)
	if f.Epoch == old.Epoch || !f.Key || !bytes.Equal(f.SPS, newSPS) || !s.Submitted(f.Epoch, f.TimeUs) {
		t.Fatal("replayed a pre-boundary frame, or missed staged IDR")
	}
	duplicate := r
	duplicate.FirstFrame = 23
	if err := s.receipt(duplicate); err != nil {
		t.Fatal(err)
	}
	if st := s.State(); st.ActiveDisplay != 1 || st.Presented || st.InputEnabled || s.Rendered(old.Epoch, old.TimeUs) || s.Rendered(f.Epoch, old.TimeUs) || s.SetInput(f.Epoch, true) {
		t.Fatal("submission or stale callback committed the target")
	}
	if !s.Rendered(f.Epoch, f.TimeUs) || s.State().ActiveDisplay != 0 || !s.State().Presented || s.Input(f.Epoch, "move", 1, 1) {
		t.Fatal("target did not settle view-only on matching presentation")
	}
	delta := issued(t, s)
	if delta.Key || delta.Epoch != f.Epoch {
		t.Fatal("missing eligible tail delta")
	}
}

func TestRejectedAndRestoredRemainViewOnlyUntilCurrentFrame(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status uint32
	}{{"rejected", proto.DisplaySwitchRejected}, {"restored", proto.DisplaySwitchRestored}} {
		t.Run(tc.name, func(t *testing.T) {
			s, l := openScript(t, nil)
			done := startReader(t, s)
			defer joinReader(t, s, done)
			req, old := beginSwitch(t, s, l, 100)
			r := proto.DisplaySwitchResult{ID: req.ID, Index: 1, Status: tc.status}
			if tc.status == proto.DisplaySwitchRestored {
				r.Width, r.Height, r.FirstFrame = 158, 92, 205
			}
			if err := s.receipt(r); err != nil {
				t.Fatal(err)
			}
			if tc.status == proto.DisplaySwitchRejected {
				feed(t, s, 101, dep)
				if s.NextFrame() != nil {
					t.Fatal("rejection reinstated dependent frames without a new presentation")
				}
				feed(t, s, 102, idr) // rejected: original stream/CSD survived
			} else {
				feed(t, s, 204, join(sps, pps, idr)) // pre-boundary CSD must be ignored
				feed(t, s, 205, idr)                 // no fresh SPS/PPS => ineligible
				if s.NextFrame() != nil {
					t.Fatal("restored display inherited stale CSD")
				}
				feed(t, s, 207, dep) // reordered before a valid IDR; must not advance high water
				feed(t, s, 206, join(sps, pps, idr))
			}
			f := issued(t, s)
			if !f.Key || f.Epoch == old.Epoch || s.State().Presented || s.SetInput(f.Epoch, true) {
				t.Fatal("previous presentation survived the switch")
			}
			confirm(t, s, f)
			if st := s.State(); st.ActiveDisplay != 1 || st.InputEnabled || !st.Presented {
				t.Fatalf("unexpected settled state: %+v", st)
			}
		})
	}
}

func TestWrongDisplayReceiptFailsSession(t *testing.T) {
	s, l := openScript(t, nil)
	done := startReader(t, s)
	req, old := beginSwitch(t, s, l, 19)
	l.host(proto.CtrlDisplaySwitched, (proto.DisplaySwitchResult{ID: req.ID, Index: 1, Width: 158, Height: 92, FirstFrame: 20}).Marshal())
	select {
	case err := <-done:
		if err == nil || s.State().Epoch != 0 || s.SetInput(old.Epoch, true) {
			t.Fatalf("wrong-index reply did not fail closed: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("session ignored an inconsistent current reply")
	}
}
