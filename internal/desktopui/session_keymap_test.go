package desktopui

import (
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestKeymapPresetTogglesWholeGroup(t *testing.T) {
	wasd := keymapPresets[2]
	rules := keymapToggle(nil, wasd)
	if len(rules) != 4 {
		t.Fatalf("toggling on added %d rules, want 4: %q", len(rules), rules)
	}
	if !keymapPresetOn(rules, wasd) {
		t.Fatalf("preset did not read as on: %q", rules)
	}
	rules = keymapToggle(rules, wasd)
	if len(rules) != 0 {
		t.Fatalf("toggling off left %q", rules)
	}
}

// Two presets may claim the same source key. The second must replace the first,
// because a table with two rules for one key cannot be parsed at all.
func TestKeymapPresetReplacesConflictingSource(t *testing.T) {
	rules := keymapToggle(nil, keymapPreset{Label: "W → Up", Rules: []string{"W=Up"}})
	rules = keymapToggle(rules, keymapPreset{Label: "W → Down", Rules: []string{"W=Down"}})
	if len(rules) != 1 {
		t.Fatalf("conflict was not replaced: %q", rules)
	}
	if keymapNormalized(rules[0]) != "w=down" {
		t.Fatalf("kept the older rule: %q", rules)
	}
}

func keymapSession() (*Session, *[]string, *error) {
	s := sampleSession()
	s.ViewOnly = false
	s.KeymapRules = []string{"CapsLock=LeftCtrl"}
	var applied []string
	applyErr := error(nil)
	s.OnKeymap = func(rules []string) error {
		if applyErr != nil {
			return applyErr
		}
		applied = rules
		return nil
	}
	return s, &applied, &applyErr
}

func TestKeymapPanelOpensWithLiveRulesAndApplies(t *testing.T) {
	s, applied, _ := keymapSession()
	s.askKeymap()
	if !s.keymapOpen || len(s.keymapDraft) != 1 {
		t.Fatalf("panel = %v, draft = %q", s.keymapOpen, s.keymapDraft)
	}
	s.keymapDraft = keymapToggle(s.keymapDraft, keymapPresets[2])
	w := ui.NewTester(s.View, 960, 640)
	if err := w.Click("应用"); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if len(*applied) != 5 {
		t.Fatalf("applied %q, want the caps rule plus four WASD rules", *applied)
	}
	if s.keymapOpen || len(s.KeymapRules) != 5 {
		t.Fatalf("panel = %v, live rules = %q", s.keymapOpen, s.KeymapRules)
	}
}

// A rejected table must keep the panel open with the reason visible: silently
// closing would look like the mapping took effect.
func TestKeymapApplyErrorKeepsPanelOpen(t *testing.T) {
	s, applied, applyErr := keymapSession()
	*applyErr = errors.New("第 1 行「W=Nosuch」: 不认识的目标按键「Nosuch」")
	s.askKeymap()
	s.keymapDraft = []string{"W=Nosuch"}
	w := ui.NewTester(s.View, 960, 640)
	if err := w.Click("应用"); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if !s.keymapOpen {
		t.Fatal("panel closed after a rejected table")
	}
	if !strings.Contains(s.keymapError, "Nosuch") {
		t.Fatalf("error not kept: %q", s.keymapError)
	}
	if len(*applied) != 0 {
		t.Fatalf("applied %q despite an error", *applied)
	}
	if !w.HasText("Nosuch") {
		t.Fatalf("error is not on screen: %q", w.Texts())
	}
}

func TestKeymapCancelKeepsLiveRules(t *testing.T) {
	s, applied, _ := keymapSession()
	s.askKeymap()
	s.keymapDraft = nil
	w := ui.NewTester(s.View, 960, 640)
	if err := w.Click("取消"); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if s.keymapOpen || len(*applied) != 0 {
		t.Fatalf("cancel applied something: open = %v, applied = %q", s.keymapOpen, *applied)
	}
	if len(s.KeymapRules) != 1 {
		t.Fatalf("live rules changed on cancel: %q", s.KeymapRules)
	}
}

// A watching session never sends keys, so the entry must explain itself rather
// than open a panel whose Apply cannot change anything.
func TestKeymapMenuIsDisabledWithoutChannel(t *testing.T) {
	for _, tc := range []struct {
		name  string
		build func() *Session
		want  string
	}{
		{name: "view-only", build: func() *Session { s, _, _ := keymapSession(); s.ViewOnly = true; return s }, want: "仅观看的会话不发送按键"},
		{name: "no channel", build: func() *Session { s := sampleSession(); s.OnKeymap = nil; return s }, want: "尚未建立控制通道"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := tc.build()
			s.askKeymap()
			if s.keymapOpen {
				t.Fatal("panel opened without a channel")
			}
			tip := s.keymapMenuTip()
			if !strings.Contains(tip, tc.want) {
				t.Fatalf("tip = %q, want it to contain %q", tip, tc.want)
			}
		})
	}
}
