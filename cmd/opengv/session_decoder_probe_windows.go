package main

import (
	"context"
	"sync"
	"time"
)

// One private probe per control child. Only the probe owns its COM/MF
// references and temporary transforms. Never tear them down from the session
// worker or call global media shutdown to interrupt a stalled native call.
type sessionDecoderProbe struct {
	once   sync.Once
	detect func() byte
	ready  chan struct{}
	mask   byte // published by closing ready, including a valid AVC-only zero
}

func newSessionDecoderProbe(detect func() byte) *sessionDecoderProbe {
	return &sessionDecoderProbe{detect: detect, ready: make(chan struct{})}
}

func (p *sessionDecoderProbe) start(ctx context.Context) {
	p.once.Do(func() {
		if ctx.Err() != nil {
			close(p.ready)
			return
		}
		// Once guards the launch, not the native call. A late result never
		// blocks sending to a departed worker. Only p survives until the
		// call returns or the dedicated child exits, not the UI or session.
		go func() {
			p.mask = p.detect()
			close(p.ready)
		}()
	})
}

// Take a snapshot without waiting. Public negotiation overlaps account/ICE
// setup and never delays the first frame if the driver is slow.
func (p *sessionDecoderProbe) readyMask() byte {
	if p != nil {
		select {
		case <-p.ready:
			return p.mask
		default:
		}
	}
	return 0
}

// connect is called by the LAN dialer or the public offer worker, never by
// the UI, media or control reader. A timeout only changes this negotiation;
// a late completion cannot initiate another dial or reply.
func (p *sessionDecoderProbe) connect(ctx context.Context, dial func(byte) error) error {
	var mask byte
	if p != nil && ctx.Err() == nil {
		timer := time.NewTimer(time.Second)
		select {
		case <-p.ready:
		case <-ctx.Done():
		case <-timer.C:
		}
		timer.Stop()
		// Prefer a published result even if the deadline was also ready.
		mask = p.readyMask()
	}
	// Cancellation wins over both a completed probe and the AVC fallback.
	if err := ctx.Err(); err != nil {
		return err
	}
	return dial(mask)
}
