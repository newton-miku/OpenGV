package nat

import (
	"bytes"
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"opengv/internal/proto"
)

// Cut both directions temporarily after admission. Then lose every 17th
// datagram at the controller's WAN edge, including acknowledgements and
// media. No OS network, keyboard, real desktop or account is involved.
type inputWANFault struct {
	until               atomic.Pointer[time.Time]
	outage, after, lost atomic.Int64
}

func (f *inputWANFault) pass() bool {
	until := f.until.Load()
	if until == nil {
		return true
	}
	if time.Now().Before(*until) {
		f.outage.Add(1)
		return false
	}
	if f.after.Add(1)%17 == 0 {
		f.lost.Add(1)
		return false
	}
	return true
}

func checkWeakDesktopInput(t *testing.T, ctx context.Context, ctl, host *DesktopPeer, f *inputWANFault) {
	t.Helper()
	if !ctl.control.Ordered() || ctl.control.MaxRetransmits() != nil || ctl.control.MaxPacketLifeTime() != nil {
		t.Fatal("unreliable keyboard channel")
	}
	// Hold a modifier and a button across the outage. As in the Windows host,
	// all recovered controls must also traverse the SwitchLink pump.
	receiver := NewSwitchLink(host, false)
	// The caller still inspects both selected pairs after the last pong.
	// Closing the switch also closes host, so let the fixture own teardown.
	t.Cleanup(receiver.Close)
	seq := []DesktopMessage{}
	key := func(e proto.InputEvent) {
		seq = append(seq, DesktopMessage{Type: proto.CtrlInputEvent, Payload: e.Marshal()})
	}
	key(proto.InputEvent{Type: proto.InKey, P1: 0xa0, P2: 42, P3: 1})
	key(proto.InputEvent{Type: proto.InMouseBtn, P1: 1, P2: 1})
	key(proto.InputEvent{Type: proto.InMouseBtn, P1: 1})
	key(proto.InputEvent{Type: proto.InKey, P1: 0xa0, P2: 42})
	for i := range 100 {
		key(pressureEvent(2 * i))
		key(pressureEvent(2*i + 1))
		key(proto.InputEvent{Type: proto.InMouseRel, P1: int32(i + 1), P2: -1})
		seq = append(seq, DesktopMessage{Type: proto.CtrlTextInput, Payload: proto.Blob([]byte(fmt.Sprintf("弱网-%03d", i)))})
	}
	seq = append(seq, DesktopMessage{Type: proto.CtrlPing})
	send := func(i int) {
		m := seq[i]
		if err := ctl.WriteControl(ctx, m.Type, m.Payload); err != nil {
			t.Fatalf("send[%d]: %v", i, err)
		}
	}
	read := func(i int) {
		m, err := receiver.ReadControl(ctx)
		if err != nil || m.Type != seq[i].Type || !bytes.Equal(m.Payload, seq[i].Payload) {
			t.Fatalf("missing, reordered or duplicated message at %d (%d): %v", i, m.Type, err)
		}
	}
	for i := range 2 {
		send(i)
		read(i)
	}
	start := time.Now()
	until := start.Add(350 * time.Millisecond)
	f.until.Store(&until)
	defer f.until.Store(nil)
	// Keep sending video in the opposite direction while keys are in flight.
	// Simulate a busy receiver by only draining once the burst is complete.
	for i := 2; i < len(seq); i++ {
		send(i)
		if i%4 == 0 {
			if err := host.WriteVideoFrame(ctx, uint16(i), make([]byte, 800)); err != nil && err != ErrDesktopBackpressure {
				t.Fatal(err)
			}
			time.Sleep(7 * time.Millisecond)
		}
	}
	for i := 2; i < len(seq); i++ {
		read(i)
	}
	f.until.Store(nil)
	if f.outage.Load() == 0 || f.lost.Load() == 0 {
		t.Fatal("fault injection did not affect the selected route")
	}
	if err := receiver.WriteControl(ctx, proto.CtrlPong, nil); err != nil {
		t.Fatal(err)
	}
	if m, err := ctl.ReadControl(ctx); err != nil || m.Type != proto.CtrlPong {
		t.Fatalf("failed heartbeat after burst: %v", err)
	}
	t.Logf("controls=%d exact order, outage drops=%d, subsequent drops=%d/%d, burst through pong=%v", len(seq)-1, f.outage.Load(), f.lost.Load(), f.after.Load(), time.Since(start).Round(time.Millisecond))
}
