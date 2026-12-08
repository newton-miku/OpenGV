package main

import (
	"testing"

	"opengv/internal/keymap"
)

// The saved file is the only thing that survives a restart, and a rejected
// table must not overwrite the mapping that was working a moment ago.
func TestKeymapStoreRoundTrip(t *testing.T) {
	t.Setenv("AppData", t.TempDir())
	if table, err := LoadKeymap(); err != nil || table.Len() != 0 {
		t.Fatalf("missing file = %v, %v; want an empty mapping", table.Len(), err)
	}
	if err := SaveKeymapRules([]string{"W=Up", " capslock = leftctrl "}); err != nil {
		t.Fatalf("save: %v", err)
	}
	table, err := LoadKeymap()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if table.Len() != 2 {
		t.Fatalf("loaded %d rules, want 2", table.Len())
	}
	if k, ok := table.Map(keymap.Key{VK: 'W'}); !ok || k.VK != 0x26 {
		t.Fatalf("W did not load as Up: %+v %v", k, ok)
	}
	if err := SaveKeymapRules([]string{"W=Nosuch"}); err == nil {
		t.Fatal("an unusable table was saved")
	}
	if again, err := LoadKeymap(); err != nil || again.Len() != 2 {
		t.Fatalf("a rejected save damaged the file: %d rules, %v", again.Len(), err)
	}
}
