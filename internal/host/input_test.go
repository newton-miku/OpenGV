package host

import (
	"testing"

	"opengv/internal/proto"
)

func TestTrackedInputKeepsBothEnterKeys(t *testing.T) {
	s, _ := newShutdownSession(false)
	main := heldKey{vk: 0x0d, scan: 0x1c}
	pad := heldKey{vk: 0x0d, scan: 0x1c, ext: true}
	s.sendKey(main, true)
	s.sendKey(pad, true)
	if len(s.heldKey) != 2 {
		t.Fatalf("tracked %d keys; want separate main and keypad Enter", len(s.heldKey))
	}
	s.sendKey(main, false)
	if len(s.heldKey) != 1 || s.heldKey[pad.id()] != pad {
		t.Fatalf("main Enter release lost held keypad Enter: %+v", s.heldKey)
	}
}

func TestTrackedInputLegacyVirtualReleaseUsesOriginalScan(t *testing.T) {
	s, effects := newShutdownSession(false)
	main := heldKey{vk: 0x0d, scan: 0x1c}
	pad := heldKey{vk: 0x0d, scan: 0x1c, ext: true}
	other := heldKey{vk: 0x41, scan: 0x1e}
	for _, k := range []heldKey{main, pad, other} {
		s.sendKey(k, true)
	}
	s.applyInput(proto.InputEvent{Type: proto.InKey, P1: 13, P4: 1})
	if len(s.heldKey) != 2 || s.heldKey[main.id()] != main {
		t.Fatalf("extended release changed main Enter: %+v", s.heldKey)
	}
	s.applyInput(proto.InputEvent{Type: proto.InKey, P1: 13})
	blockShutdownInput(t, effects, []string{"key 13 28 true false", "key 13 28 true true", "key 65 30 true false", "key 13 28 false true", "key 13 28 false false"})
	if len(s.heldKey) != 1 || s.heldKey[other.id()] != other {
		t.Fatalf("unrelated key was removed: %+v", s.heldKey)
	}
}

func TestTrackedInputPartialLegacyRelease(t *testing.T) {
	s, _ := newShutdownSession(false)
	rejects := -1 // the unsigned native counter wraps on the next failure
	s.inputOps.rejected = func() int { return rejects }
	var mainUps, padUps int
	s.inputOps.key = func(_, scan int, down, ext bool) {
		if down {
			return
		}
		if scan != 28 {
			t.Fatal("lost original scan")
		}
		if ext {
			padUps++
			if padUps == 1 {
				rejects++
			}
		} else {
			mainUps++
		}
	}
	for _, ext := range []int32{0, 1} {
		s.applyInput(proto.InputEvent{Type: proto.InKey, P1: 13, P2: 28, P3: 1, P4: ext})
	}
	s.applyInput(proto.InputEvent{Type: proto.InKey, P1: 13})
	if mainUps != 1 || padUps != 1 || len(s.heldKey) != 1 || s.inputRejected != 1 {
		t.Fatalf("main=%d pad=%d held=%d rejected=%d", mainUps, padUps, len(s.heldKey), s.inputRejected)
	}
	s.stopInput()
	if mainUps != 1 || padUps != 2 || len(s.heldKey) != 0 {
		t.Fatalf("release retried the wrong key: main=%d pad=%d", mainUps, padUps)
	}
}
