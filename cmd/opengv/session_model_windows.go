package main

import (
	"context"
	"sync"
)

// modelMailbox coalesces UI state independently of the latest-picture slot.
// A blocked window (even a blocked call to PostMessage) must not stall the
// render worker. No frame handles or borrowed pixels enter this mailbox.
type modelMailbox struct {
	mu            sync.Mutex
	wake          chan struct{}
	waiting       bool
	model         liveSessionModel
	width, height int
}

func newModelMailbox(ctx context.Context, workers *sync.WaitGroup, post func(func()), apply func(liveSessionModel, int, int)) *modelMailbox {
	m := &modelMailbox{wake: make(chan struct{}, 1)}
	workers.Go(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-m.wake:
				if ctx.Err() != nil {
					return
				}
				post(func() {
					m.mu.Lock()
					model, w, h := m.model, m.width, m.height
					m.waiting = false
					m.mu.Unlock()
					if ctx.Err() == nil {
						apply(model, w, h)
					}
				})
			}
		}
	})
	return m
}

func (m *modelMailbox) publish(model liveSessionModel, w, h int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.model, m.width, m.height = model, w, h
	m.notifyLocked()
}

// A replacement video-only frame can be the first successful presentation.
// Preserve the latest status and never revive a disconnected session.
func (m *modelMailbox) presented(w, h int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.model.ended || w <= 0 || h <= 0 {
		return
	}
	m.width, m.height = w, h
	m.notifyLocked()
}

func (m *modelMailbox) notifyLocked() {
	if !m.waiting {
		m.waiting = true
		m.wake <- struct{}{}
	}
}
