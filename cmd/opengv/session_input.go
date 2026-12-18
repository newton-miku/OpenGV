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

// Keep the UI nonblocking during a short transport stall. Motion, scrolling
// and auto-repeat must not take the last slots needed for discrete edges.
const (
	liveInputLimit   = 512
	liveInputReserve = 128
	liveWheelLimit   = 1200
)

// An optional absolute position and its button/scroll event travel together.
type liveInputItem struct {
	event, position proto.InputEvent
	repeat          bool
	queued          time.Duration // Monotonic offset from the queue's start.
}

type liveInputQueue struct {
	mu               sync.Mutex
	items            [liveInputLimit]liveInputItem
	head, count      int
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
	// Physical down -> mapped release. A mapping edit while a key is held
	// cannot redirect its repeat or leave its previous remote target down.
	heldMapping map[proto.InputEvent]proto.InputEvent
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
	// The catalog enumerates digits in VK order (0..9). Windows uses the
	// scan first, and the physical number row runs from 1 through 9, then 0.
	if mapped.VK == '0' {
		mapped.Scan = 0x0b
	} else if mapped.VK >= '1' && mapped.VK <= '9' {
		mapped.Scan = 0x02 + (mapped.VK - '1')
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

// mapHeldKey pairs physical edges before they lose their identity. Only the
// first press and last release of a shared target change its state. Called
// under q.mu, including when a reset is pending for the previous focus.
func (q *liveInputQueue) mapHeldKey(item *liveInputItem) bool {
	physical := item.event
	physical.P3 = 0
	mapped, held := q.heldMapping[physical]
	if !held {
		if item.event.P3 == 0 || item.repeat {
			return false // A late tail cannot claim another physical key's mapping.
		}
		mapped = q.mapKey(physical)
		if q.heldMapping == nil {
			q.heldMapping = make(map[proto.InputEvent]proto.InputEvent)
		}
		q.heldMapping[physical] = mapped
	} else if item.event.P3 == 0 {
		delete(q.heldMapping, physical)
	}
	if !held || item.event.P3 == 0 {
		for other, target := range q.heldMapping {
			if other != physical && target == mapped {
				return false
			}
		}
	}
	mapped.P3 = item.event.P3
	item.event = mapped
	return true
}

// handle runs on the UI thread and never waits for the socket. Coalesce only
// adjacent compatible events. Saturating the queue with discrete edges ends
// the session instead of losing a key-up.
func (q *liveInputQueue) handle(in desktopui.SessionInput) bool {
	item, ok := liveInputFromUI(in, q.wheelDIPs)
	if !ok {
		return false
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed || q.overflow {
		return false
	}
	lastIndex := (q.head + q.count + len(q.items) - 1) % len(q.items)
	switch item.event.Type {
	case proto.InMouseAbs:
		if q.count > 0 && q.items[lastIndex].event.Type == proto.InMouseAbs {
			item.queued = time.Since(q.started) // Only the latest position survives.
			q.items[lastIndex] = item
			return true
		}
	case proto.InMouseRel:
		// Relative motion is additive: keep the oldest contributing timestamp.
		if q.count > 0 && q.items[lastIndex].event.Type == proto.InMouseRel {
			last := &q.items[lastIndex].event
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
	case proto.InMouseWheel:
		// Preserve direction changes and the original scroll target. As with
		// relative motion, keep the oldest contributing timestamp.
		last := &q.items[lastIndex]
		if q.count > 0 && last.event.Type == proto.InMouseWheel && last.position == item.position &&
			(last.event.P1 > 0) == (item.event.P1 > 0) {
			if delta := last.event.P1 + item.event.P1; delta >= -liveWheelLimit && delta <= liveWheelLimit {
				last.event.P1 = delta
				return true
			}
		}
	case proto.InKey:
		if !q.mapHeldKey(&item) {
			return true
		}
	}
	edge := item.event.Type == proto.InMouseBtn || item.event.Type == proto.InKey && !item.repeat
	if !edge && q.count >= len(q.items)-liveInputReserve {
		return true
	}
	if q.count == len(q.items) {
		q.overflow = true
		q.notify()
		return true
	}
	item.queued = time.Since(q.started)
	q.items[(q.head+q.count)%len(q.items)] = item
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
	q.head, q.count = 0, 0
	clear(q.heldMapping)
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
	send := func(event proto.InputEvent, current func() bool) error {
		if err := link.sendWhen(proto.CtrlInputEvent, event.Marshal(), current); err != nil {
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
			item = q.items[q.head]
			q.head = (q.head + 1) % len(q.items)
			q.count--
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
				if err := send(proto.InputEvent{Type: proto.InMouseBtn, P1: int32(index)}, nil); err != nil {
					return err
				}
				buttons[index] = false
			}
			for release := range keys {
				if err := send(release, nil); err != nil {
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
		var release proto.InputEvent
		switch e.Type {
		case proto.InKey:
			release = e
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
		case proto.InMouseBtn:
			if e.P1 < 1 || e.P1 >= int32(len(buttons)) {
				continue
			}
			if buttons[e.P1] == (e.P2 != 0) {
				continue
			}
		}
		// Focus can change during paste sync or while waiting for the control
		// writer. Check under its write lock, once for the entire item. Only
		// this goroutine can consume a pending reset, on the next iteration.
		start := time.Since(q.started)
		first := e
		if item.position.Type != 0 {
			first = item.position
		}
		started := false
		err := send(first, func() bool {
			q.mu.Lock()
			started = q.resetAck == nil && !q.overflow
			q.mu.Unlock()
			return started
		})
		if err != nil {
			return err
		}
		if !started {
			continue
		}
		if item.position.Type != 0 {
			if err := send(e, nil); err != nil {
				return err
			}
		}
		// Only complete writes affect the synthetic releases and latency.
		switch e.Type {
		case proto.InKey:
			if e.P3 == 0 {
				delete(keys, release)
			} else {
				keys[release] = struct{}{}
			}
		case proto.InMouseBtn:
			buttons[e.P1] = e.P2 != 0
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
	case desktopui.InputPointerMove, ui.InputPointerDown, ui.InputPointerUp:
		if ev.Pointer != ui.PointerMouse {
			break
		}
		if ev.Kind == desktopui.InputPointerMove {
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
	case desktopui.InputScroll:
		if !in.Inside || math.IsNaN(float64(in.ScrollDY)) || wheelDIPs <= 0 {
			break
		}
		delta := int32(math.Round(min(liveWheelLimit, max(-liveWheelLimit, -float64(in.ScrollDY)*120/wheelDIPs))))
		if delta == 0 {
			break
		}
		return liveInputItem{position: abs, event: proto.InputEvent{Type: proto.InMouseWheel, P1: delta}}, true
	case ui.InputKeyDown, ui.InputKeyUp:
		event, ok := liveWindowsKey(ev)
		return liveInputItem{event: event, repeat: ev.Kind == ui.InputKeyDown && ev.Repeat}, ok
	}
	return liveInputItem{}, false
}

func liveInputBit(v bool) int32 {
	if v {
		return 1
	}
	return 0
}
