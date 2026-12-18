package nat

import (
	"context"
	"encoding/binary"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/pion/webrtc/v4"
	"opengv/internal/proto"
)

func inputPressurePeer() *DesktopPeer {
	p := &DesktopPeer{done: make(chan struct{}), messages: make(chan DesktopMessage, 64)}
	p.granted.Store(true)
	return p
}

func TestDesktopControlBackpressure(t *testing.T) {
	for _, stop := range []string{"drain", "cancel", "close", "stuck"} {
		t.Run(stop, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := inputPressurePeer()
				defer p.fail()
				p.controlDrained = make(chan struct{}, 1)
				var amount atomic.Uint64
				amount.Store(desktopControlLimit - 10)
				p.controlDrained <- struct{}{} // a stale threshold event cannot grant space
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				result := make(chan error, 1)
				go func() { result <- p.awaitControlSpace(ctx, amount.Load, 25) }()
				synctest.Wait()
				if len(result) != 0 {
					t.Fatal("sent over the limit")
				}
				want := error(nil)
				switch stop {
				case "drain":
					amount.Store(0)
					p.controlDrained <- struct{}{}
				case "cancel":
					cancel()
					want = context.Canceled
				case "close":
					p.fail()
					want = ErrDesktopClosed
				case "stuck":
					time.Sleep(desktopControlStall)
					want = ErrDesktopClosed
				}
				synctest.Wait()
				select {
				case got := <-result:
					if got != want {
						t.Fatalf("got %v, want %v", got, want)
					}
				default:
					t.Fatal("writer failed to wake up")
				}
				if (p.check(t.Context()) != nil) != (want == ErrDesktopClosed) {
					t.Fatal("wrong connection state")
				}
			})
		})
	}
}

func TestDesktopControlStalledReceiver(t *testing.T) {
	for _, stop := range []string{"cancel", "close", "stuck"} {
		t.Run(stop, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := inputPressurePeer()
				defer p.fail()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				for i := range cap(p.messages) {
					deliverPressureInput(p, i)
				}
				returned := make(chan struct{})
				go func() {
					defer close(returned)
					if stop == "cancel" {
						if enqueueDesktopControl(ctx, p.done, p.messages, DesktopMessage{}) {
							t.Error("enqueued after cancel")
						}
					} else {
						deliverPressureInput(p, cap(p.messages))
					}
				}()
				synctest.Wait()
				select {
				case <-returned:
					t.Fatal("no grace period")
				default:
				}
				switch stop {
				case "cancel":
					cancel()
				case "close":
					p.fail()
				case "stuck":
					time.Sleep(desktopControlStall)
				}
				synctest.Wait()
				select {
				case <-returned:
				default:
					t.Fatal("stuck reader")
				}
				if (p.check(t.Context()) != nil) != (stop != "cancel") {
					t.Fatal("wrong connection state")
				}
			})
		})
	}
}

func pressureEvent(i int) proto.InputEvent {
	return proto.InputEvent{Type: proto.InKey, P1: 'A' + int32(i/2%26), P3: int32(1 - i%2)}
}

func deliverPressureInput(p *DesktopPeer, i int) {
	frame := make([]byte, 5)
	frame[0] = desktopControl
	binary.LittleEndian.PutUint32(frame[1:], proto.CtrlInputEvent)
	p.receiveControl(webrtc.DataChannelMessage{Data: append(frame, pressureEvent(i).Marshal()...)})
}

func TestDesktopControlConsumerPause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := inputPressurePeer()
		defer p.fail()
		const total = 400
		go func() {
			for i := range total {
				deliverPressureInput(p, i)
			}
		}()
		synctest.Wait()
		if len(p.messages) != cap(p.messages) {
			t.Fatal("did not saturate receiver")
		}
		time.Sleep(450 * time.Millisecond)
		if err := p.check(t.Context()); err != nil {
			t.Fatalf("consumer pause closed session at %d messages: %v", len(p.messages), err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		for i := range total {
			m, err := p.ReadControl(ctx)
			if err != nil {
				t.Fatalf("message %d: %v", i, err)
			}
			e, err := proto.ParseInputEvent(m.Payload)
			if err != nil || m.Type != proto.CtrlInputEvent || e != pressureEvent(i) {
				t.Fatalf("unexpected input at %d: %+v %v", i, e, err)
			}
		}
		synctest.Wait()
		if len(p.messages) != 0 {
			t.Fatal("duplicates after recovery")
		}
	})
}
