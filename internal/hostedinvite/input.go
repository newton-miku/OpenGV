package hostedinvite

import (
	"context"
	"encoding/json"
	"sync"

	"opengv/internal/proto"
	"opengv/internal/webinput"
)

// One tracker for exactly one channel and native session. A rejected message
// seals the gate synchronously: even a following valid message cannot slip in
// while the connection shutdown is running. Native session EOF is the backstop
// if release itself fails.
type inputGate struct {
	ctx                    context.Context
	send                   func(proto.InputEvent) error
	mu                     sync.Mutex
	tracker                webinput.Tracker
	video, enabled, sealed bool
}

func (g *inputGate) idrWritten() { g.mu.Lock(); g.video = true; g.mu.Unlock() }

func (g *inputGate) stop() { g.mu.Lock(); defer g.mu.Unlock(); g.seal() }

func (g *inputGate) seal() {
	if !g.sealed {
		g.enabled = false
		g.sealed = true
		_ = g.tracker.Reset(g.send)
	}
}

func (g *inputGate) message(text bool, b []byte) (err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.sealed || g.ctx.Err() != nil {
		g.seal()
		return errClosed
	}
	defer func() {
		if err != nil {
			g.seal()
		}
	}()
	if !text || len(b) == 0 || len(b) > maxInput {
		return errInvalid
	}
	m, err := parseObject(b, 8)
	if err != nil {
		return errInvalid
	}
	switch m.str("type") {
	case "input-mode":
		var on bool
		if !m.is("type", "enabled") || json.Unmarshal(m["enabled"], &on) != nil {
			return errInvalid
		}
		if !on {
			g.enabled = false
			if g.tracker.Reset(g.send) != nil {
				return errMedia
			}
		} else {
			g.enabled = g.video
		}
	case "input":
		var event webinput.Message
		if json.Unmarshal(b, &event) != nil {
			return errInvalid
		}
		if g.enabled && g.tracker.Apply(event, g.send) != nil {
			return errMedia
		}
	default:
		return errInvalid
	}
	return nil
}
