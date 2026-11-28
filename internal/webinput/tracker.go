package webinput

import (
	"errors"
	"slices"
	"sync"

	"opengv/internal/proto"
)

// Tracker belongs to one admitted native control session. Its zero value is
// ready to use. Apply and Reset serialize writes, so attached positions cannot
// be split from their edges by another input. The sender must not re-enter
// this tracker. Stop accepting input before the final Reset on disconnect.
type Tracker struct {
	mu   sync.Mutex
	held []proto.InputEvent // exact release packets, in down order; bounded by allowlist
}

var errNoSender = errors.New("webinput: missing event sender")

// Apply validates the complete message before sending anything. Duplicate
// downs and orphan ups are ignored, including any attached position. A sender
// error is terminal for the transport: close it so the host releases any
// inputs it received even if write completion was ambiguous.
func (t *Tracker) Apply(m Message, send func(proto.InputEvent) error) error {
	c, err := m.translate()
	if err != nil {
		return err
	}
	if send == nil {
		return errNoSender
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if m.Kind == "reset" {
		return t.resetLocked(send)
	}

	release := c.event
	var down bool
	tracked := true
	switch release.Type {
	case proto.InKey:
		down, release.P3 = release.P3 == 1, 0
	case proto.InMouseBtn:
		down, release.P2 = release.P2 == 1, 0
	default:
		tracked = false
	}
	var index int
	if tracked {
		index = slices.Index(t.held, release)
		if down == (index >= 0) {
			return nil
		}
	}
	if c.position.Type != 0 {
		if err := send(c.position); err != nil {
			return err
		}
	}
	if err := send(c.event); err != nil {
		return err
	}
	if tracked {
		if down {
			t.held = append(t.held, release)
		} else {
			t.held = slices.Delete(t.held, index, index+1)
		}
	}
	return nil
}

// Reset releases only outstanding successful downs, newest first (e.g. a
// click or letter before its modifier). Already released edges are never
// repeated. Stop on the first send error rather than writing past a broken
// native frame; the host's session EOF cleanup is the final backstop.
func (t *Tracker) Reset(send func(proto.InputEvent) error) error {
	if send == nil {
		return errNoSender
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.resetLocked(send)
}

func (t *Tracker) resetLocked(send func(proto.InputEvent) error) error {
	for n := len(t.held); n > 0; n-- {
		if err := send(t.held[n-1]); err != nil {
			return err
		}
		t.held = t.held[:n-1]
	}
	return nil
}
