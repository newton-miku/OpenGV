package nat

import (
	"context"
	"time"
)

// The reliable channel can release a large ordered burst after a retransmit.
// Let its single reader apply backpressure instead of closing on the first
// full slot. A stalled consumer still triggers held-input cleanup. Media
// uses separate readers and must never wait on this queue.
const desktopControlStall = 2 * time.Second

func enqueueDesktopControl(ctx context.Context, done <-chan struct{}, queue chan<- DesktopMessage, msg DesktopMessage) bool {
	if ctx.Err() != nil {
		return false
	}
	select {
	case <-done:
		return false
	default:
	}
	select {
	case queue <- msg:
		return true
	default:
	}
	timer := time.NewTimer(desktopControlStall)
	defer timer.Stop()
	select {
	case queue <- msg:
		return true
	case <-ctx.Done():
	case <-done:
	case <-timer.C:
	}
	return false
}

// Called with controlMu held. Only the writer sleeps. A capacity-one
// notification covers a crossing between checking the amount and waiting.
// Always recheck the actual backlog, including after stale notifications.
func (p *DesktopPeer) awaitControlSpace(ctx context.Context, buffered func() uint64, size uint64) error {
	if buffered() <= desktopControlLimit-size {
		return nil
	}
	timer := time.NewTimer(desktopControlStall)
	defer timer.Stop()
	for buffered() > desktopControlLimit-size {
		select {
		case <-p.controlDrained:
		case <-p.done:
			return ErrDesktopClosed
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			if err := p.check(ctx); err != nil {
				return err
			}
			if buffered() <= desktopControlLimit-size {
				break
			}
			p.fail()
			return ErrDesktopClosed
		}
	}
	return p.check(ctx)
}
