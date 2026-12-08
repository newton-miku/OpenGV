package keymap

import (
	"strings"
	"testing"
)

func TestParseMapsNamesToHostKeys(t *testing.T) {
	table, err := Parse([]string{"# 游戏用", "", "W=Up", "A=Left", " caps = leftctrl "})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got := table.Len(); got != 3 {
		t.Fatalf("rules = %d, want 3", got)
	}
	if k, ok := table.Map(Key{VK: 'W'}); !ok || k != (Key{VK: 0x26, Scan: 0x48, Ext: 1}) {
		t.Fatalf("W mapped to %+v, %v", k, ok)
	}
	if k, ok := table.Map(Key{VK: 0x14}); !ok || k.VK != 0xa2 {
		t.Fatalf("CapsLock mapped to %+v, %v", k, ok)
	}
	// Unmapped keys must stay byte-identical, including their scan code.
	if _, ok := table.Map(Key{VK: 'Q', Scan: 0x10}); ok {
		t.Fatal("unmapped key was rewritten")
	}
}

func TestParseRejectsWhatCannotWork(t *testing.T) {
	cases := map[string][]string{
		"missing equals":   {"W"},
		"unknown source":   {"Nousuch=Up"},
		"unknown target":   {"W=Nosuch"},
		"self mapping":     {"W=W"},
		"duplicate source": {"W=Up", "w=Down"},
	}
	for name, lines := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse(lines); err == nil {
				t.Fatalf("parse(%q) accepted an unusable rule", lines)
			}
		})
	}
}

func TestParseErrorNamesLineAndRule(t *testing.T) {
	_, err := Parse([]string{"W=Up", "X=Nosuch"})
	if err == nil {
		t.Fatal("expected an error")
	}
	msg := err.Error()
	for _, want := range []string{"第 2 行", "X=Nosuch", "nosuch"} {
		if !strings.Contains(strings.ToLower(msg), strings.ToLower(want)) {
			t.Fatalf("message %q missing %q", msg, want)
		}
	}
}

func TestZeroTablePassesEverythingThrough(t *testing.T) {
	var table Table
	if table.Len() != 0 {
		t.Fatalf("zero table has %d rules", table.Len())
	}
	if _, ok := table.Map(Key{VK: 'A'}); ok {
		t.Fatal("zero table rewrote a key")
	}
	if lines := table.Lines(); len(lines) != 0 {
		t.Fatalf("zero table rendered %q", lines)
	}
}

// What the panel shows must parse back to the same table, otherwise applying a
// saved configuration would silently change it.
func TestLinesRoundTrip(t *testing.T) {
	table, err := Parse([]string{"W=Up", "CapsLock=LeftCtrl"})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	again, err := Parse(table.Lines())
	if err != nil {
		t.Fatalf("reparse: %v", err)
	}
	if again.Len() != table.Len() {
		t.Fatalf("round trip lost rules: %q", table.Lines())
	}
	for _, r := range table.Rules() {
		k, ok := again.Map(r.Source)
		if !ok || k != r.Target {
			t.Fatalf("rule %s=%s changed: %+v %v", r.From, r.To, k, ok)
		}
	}
}
