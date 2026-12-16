package main

import (
	"context"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"opengv/internal/desktopui"
	"opengv/internal/keymap"
	"opengv/internal/proto"
)

const liveInputLimit = 128

// An optional absolute position and its button/scroll event travel together.
type liveInputItem struct {
	event, position proto.InputEvent
	repeat          bool
	queued          time.Duration // Monotonic offset from the queue's start.
}

type liveInputQueue struct {
	mu               sync.Mutex
	items            [liveInputLimit]liveInputItem
	count            int
	overflow, closed bool
	resetAck         chan struct{}
	wake, done       chan struct{}
	wheelDIPs        float64
	started          time.Time
	latency          liveInputLatency
	// km is the live key mapping. The panel rewrites it on the UI thread and the
	// sender reads it there too, but the mutex keeps the reader honest.
	kmMu sync.Mutex
	km   keymap.Table
}

func newLiveInputQueue(wheelDIPs float64) *liveInputQueue {
	return &liveInputQueue{
		wake: make(chan struct{}, 1), done: make(chan struct{}),
		wheelDIPs: wheelDIPs, started: time.Now(),
	}
}

// setKeymap installs the mapping the sender applies from now on. An empty
// table restores pass-through without any other change.
func (q *liveInputQueue) setKeymap(t keymap.Table) {
	q.kmMu.Lock()
	q.km = t
	q.kmMu.Unlock()
}

// mapKey rewrites a key event through the mapping. Only key edges are touched:
// motion, buttons and wheel have no mapping and stay byte-identical. The press
// flag survives, so a remapped key releases the same key it pressed.
func (q *liveInputQueue) mapKey(e proto.InputEvent) proto.InputEvent {
	if e.Type != proto.InKey {
		return e
	}
	q.kmMu.Lock()
	table := q.km
	q.kmMu.Unlock()
	if table.Len() == 0 {
		return e
	}
	mapped, ok := table.Map(keymap.Key{VK: e.P1, Scan: e.P2, Ext: e.P4})
	if !ok {
		return e
	}
	e.P1, e.P2, e.P4 = mapped.VK, mapped.Scan, mapped.Ext
	return e
}

func (q *liveInputQueue) notify() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// handle runs on the UI thread and never waits for the socket. Coalesce only
// adjacent motion; never cross a click, wheel event or key edge. Saturating
// the queue with discrete events ends the session instead of losing a key-up.
func (q *liveInputQueue) handle(in desktopui.SessionInput) bool {
	item, ok := liveInputFromUI(in, q.wheelDIPs)
	if !ok {
		return false
	}
	item.event = q.mapKey(item.event)
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed || q.overflow {
		return false
	}
	motion := item.event.Type == proto.InMouseAbs || item.event.Type == proto.InMouseRel
	switch item.event.Type {
	case proto.InMouseAbs:
		if q.count > 0 && q.items[q.count-1].event.Type == proto.InMouseAbs {
			item.queued = time.Since(q.started) // Only the latest position survives.
			q.items[q.count-1] = item
			return true
		}
	case proto.InMouseRel:
		// Relative motion is additive: keep the oldest contributing timestamp.
		if q.count > 0 && q.items[q.count-1].event.Type == proto.InMouseRel {
			last := &q.items[q.count-1].event
			x, y := last.P1+item.event.P1, last.P2+item.event.P2
			if x >= -32767 && x <= 32767 && y >= -32767 && y <= 32767 {
				last.P1, last.P2 = x, y
				if x == 0 && y == 0 {
					q.count--
				}
				return true
			}
			// A fast turn may exceed one wire packet. Keep the next delta
			// in a separate slot rather than discarding the remainder.
		}
	}
	if q.count == len(q.items) {
		if !motion && !item.repeat {
			q.overflow = true
			q.notify()
		}
		return true
	}
	item.queued = time.Since(q.started)
	q.items[q.count] = item
	q.count++
	q.notify()
	return true
}

func (q *liveInputQueue) reset() { q.requestReset() }

// Discard input no longer relevant to the foreground scene. A writer already
// sending an item finishes that item and then releases what actually went out.
func (q *liveInputQueue) requestReset() <-chan struct{} {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.count = 0
	q.latency.reset()
	if q.closed {
		return nil
	}
	if q.resetAck == nil {
		q.resetAck = make(chan struct{})
	}
	q.notify()
	return q.resetAck
}

func (q *liveInputQueue) beforeDisplay(ctx context.Context) error {
	ack := q.requestReset()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-q.done:
		return fmt.Errorf("键鼠通道已关闭")
	case <-ack:
		return nil
	}
}

// run is started only after the normal session handshake; it owns the state
// of keys and buttons that actually went out. The host releases any remainder
// if the connection closes or a write fails.
func (q *liveInputQueue) run(ctx context.Context, link *liveLink) error {
	defer func() {
		q.mu.Lock()
		q.closed = true
		q.count = 0
		q.mu.Unlock()
		close(q.done)
	}()
	if link.watchOnly {
		return fmt.Errorf("仅观看会话未启用键鼠")
	}
	keys := make(map[proto.InputEvent]struct{}) // Identity is the complete release packet.
	var buttons [4]bool
	send := func(event proto.InputEvent) error {
		if err := link.send(proto.CtrlInputEvent, event.Marshal()); err != nil {
			return fmt.Errorf("发送键鼠输入：%w", err)
		}
		return nil
	}
	for ctx.Err() == nil {
		q.mu.Lock()
		over, ack := q.overflow, q.resetAck
		var item liveInputItem
		if ack != nil {
			q.resetAck = nil
		} else if q.count > 0 {
			item = q.items[0]
			q.count--
			copy(q.items[:q.count], q.items[1:q.count+1])
		}
		q.mu.Unlock()
		if over {
			return fmt.Errorf("键鼠发送积压，会话已断开，请重新连接")
		}
		if ack != nil {
			for index, held := range buttons {
				if !held {
					continue
				}
				if err := send(proto.InputEvent{Type: proto.InMouseBtn, P1: int32(index)}); err != nil {
					return err
				}
				buttons[index] = false
			}
			for release := range keys {
				if err := send(release); err != nil {
					return err
				}
				delete(keys, release)
			}
			close(ack)
			continue
		}
		if item.event.Type == 0 {
			select {
			case <-ctx.Done():
				return nil
			case <-q.wake:
			}
			continue
		}

		e := item.event
		switch e.Type {
		case proto.InKey:
			release := e
			release.P3 = 0
			_, held := keys[release]
			if !held && (e.P3 == 0 || item.repeat) {
				continue
			}
			// Only a fresh Ctrl(+Shift)+V asks the poller to synchronize.
			if !held && e.P1 == 'V' && clipboardPasteChord(keys) {
				if err := link.beforePaste(ctx); err != nil {
					return err
				}
				if ctx.Err() != nil {
					return nil
				}
			}
			if e.P3 == 0 {
				delete(keys, release)
			} else {
				keys[release] = struct{}{}
			}
		case proto.InMouseBtn:
			if e.P1 < 1 || e.P1 >= int32(len(buttons)) {
				continue
			}
			if buttons[e.P1] == (e.P2 != 0) {
				continue
			}
			buttons[e.P1] = e.P2 != 0
		}
		// A position and its action are one item. Count only complete writes,
		// never filtered edges or the synthetic releases above.
		start := time.Since(q.started)
		if item.position.Type != 0 {
			if err := send(item.position); err != nil {
				return err
			}
		}
		if err := send(e); err != nil {
			return err
		}
		q.recordLatency(item.queued, start, time.Since(q.started))
	}
	return nil
}

func liveInputFromUI(in desktopui.SessionInput, wheelDIPs float64) (liveInputItem, bool) {
	ev := in.Event
	if ev.Canceled {
		return liveInputItem{}, false
	}
	abs := proto.InputEvent{Type: proto.InMouseAbs, P1: min(65535, max(0, in.X)), P2: min(65535, max(0, in.Y))}
	if in.Rel {
		// The peer cursor is already where the user left it; an absolute position on a
		// click would teleport it before the button lands.
		abs = proto.InputEvent{}
	}
	switch ev.Kind {
	case ui.InputPointerMove, ui.InputPointerDown, ui.InputPointerUp:
		if ev.Pointer != ui.PointerMouse {
			break
		}
		if ev.Kind == ui.InputPointerMove {
			if !in.Inside && ev.Button < 0 {
				break
			}
			if in.Rel {
				dx := min(32767, max(-32767, in.DX))
				dy := min(32767, max(-32767, in.DY))
				if dx == 0 && dy == 0 {
					break
				}
				return liveInputItem{event: proto.InputEvent{Type: proto.InMouseRel, P1: dx, P2: dy}}, true
			}
			return liveInputItem{event: abs}, true
		}
		if ev.Button < 0 || ev.Button > 2 || (ev.Kind == ui.InputPointerDown && !in.Inside) {
			break
		}
		return liveInputItem{position: abs, event: proto.InputEvent{
			Type: proto.InMouseBtn, P1: int32(ev.Button + 1), P2: liveInputBit(ev.Kind == ui.InputPointerDown),
		}}, true
	case ui.InputScroll:
		if !in.Inside || math.IsNaN(float64(ev.DY)) || wheelDIPs <= 0 {
			break
		}
		delta := int32(math.Round(min(1200, max(-1200, -float64(ev.DY)*120/wheelDIPs))))
		if delta == 0 {
			break
		}
		return liveInputItem{position: abs, event: proto.InputEvent{Type: proto.InMouseWheel, P1: delta}}, true
	case ui.InputKeyDown, ui.InputKeyUp:
		event, ok := liveWindowsKey(ev)
		return liveInputItem{event: event, repeat: ev.Repeat}, ok
	}
	return liveInputItem{}, false
}

func liveInputBit(v bool) int32 {
	if v {
		return 1
	}
	return 0
}
