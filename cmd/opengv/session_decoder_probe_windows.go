package main

import (
	"context"
	"sync"
	"time"
)

// One private probe per LAN control child. Only the probe owns its COM/MF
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

// connect runs synchronously on the session worker, after window setup.
// A nil probe is the ordinary view-only path. A timeout only changes this
// negotiation's offer; a late completion cannot initiate another connection.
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
		select {
		case <-p.ready:
			mask = p.mask
		default:
		}
	}
	// Cancellation wins over both a completed probe and the AVC fallback.
	if err := ctx.Err(); err != nil {
		return err
	}
	return dial(mask)
}
