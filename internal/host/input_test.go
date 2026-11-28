package host

import "testing"

func TestTrackedInputKeepsBothEnterKeys(t *testing.T) {
	s := session{heldKey: make(map[heldKeyID]heldKey)}
	main := heldKey{vk: 0x0d, scan: 0x1c}
	pad := heldKey{vk: 0x0d, scan: 0x1c, ext: true}
	s.trackKey(main, true)
	s.trackKey(pad, true)
	if len(s.heldKey) != 2 {
		t.Fatalf("tracked %d keys; want separate main and keypad Enter", len(s.heldKey))
	}
	s.trackKey(main, false)
	if len(s.heldKey) != 1 || s.heldKey[pad.id()] != pad {
		t.Fatalf("main Enter release lost held keypad Enter: %+v", s.heldKey)
	}
}

func TestTrackedInputLegacyVirtualReleaseUsesOriginalScan(t *testing.T) {
	s := session{heldKey: make(map[heldKeyID]heldKey)}
	main := heldKey{vk: 0x0d, scan: 0x1c}
	pad := heldKey{vk: 0x0d, scan: 0x1c, ext: true}
	other := heldKey{vk: 0x41, scan: 0x1e}
	for _, k := range []heldKey{main, pad, other} {
		s.trackKey(k, true)
	}
	if got := s.trackKey(heldKey{vk: 0x0d, ext: true}, false); len(got) != 1 || got[0] != pad {
		t.Fatalf("extended virtual release = %+v, want keypad Enter only", got)
	}
	if got := s.trackKey(heldKey{vk: 0x0d}, false); len(got) != 1 || got[0] != main {
		t.Fatalf("legacy virtual release = %+v, want remaining Enter", got)
	}
	if len(s.heldKey) != 1 || s.heldKey[other.id()] != other {
		t.Fatalf("unrelated key was removed: %+v", s.heldKey)
	}
}
