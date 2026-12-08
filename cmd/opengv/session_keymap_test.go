package main

import (
	"testing"

	"opengv/internal/keymap"
	"opengv/internal/proto"
)

// The mapping must rewrite exactly the key edges and leave every other event
// byte-identical, including the scan code the host prefers.
func TestInputQueueRewritesMappedKeys(t *testing.T) {
	q := newLiveInputQueue(99)
	table, err := keymap.Parse([]string{"W=Up"})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	q.setKeymap(table)
	down := q.mapKey(proto.InputEvent{Type: proto.InKey, P1: 'W', P2: 0x11, P3: 1})
	if want := (proto.InputEvent{Type: proto.InKey, P1: 0x26, P2: 0x48, P3: 1, P4: 1}); down != want {
		t.Fatalf("key down = %+v, want %+v", down, want)
	}
	up := q.mapKey(proto.InputEvent{Type: proto.InKey, P1: 'W', P2: 0x11})
	if want := (proto.InputEvent{Type: proto.InKey, P1: 0x26, P2: 0x48, P4: 1}); up != want {
		t.Fatalf("key up = %+v, want %+v", up, want)
	}
	if got := q.mapKey(proto.InputEvent{Type: proto.InKey, P1: 'Q', P2: 0x10, P3: 1}); got != (proto.InputEvent{Type: proto.InKey, P1: 'Q', P2: 0x10, P3: 1}) {
		t.Fatalf("unmapped key changed: %+v", got)
	}
	mouse := proto.InputEvent{Type: proto.InMouseBtn, P1: 'W', P2: 1}
	if got := q.mapKey(mouse); got != mouse {
		t.Fatalf("mouse event changed: %+v", got)
	}
	q.setKeymap(keymap.Table{})
	if got := q.mapKey(proto.InputEvent{Type: proto.InKey, P1: 'W', P2: 0x11, P3: 1}); got.P1 != 'W' {
		t.Fatalf("cleared mapping still rewrote a key: %+v", got)
	}
}
