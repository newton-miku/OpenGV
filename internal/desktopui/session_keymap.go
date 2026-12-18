package desktopui

import (
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Key mapping rewrites the key this side sends, so a remote game that expects
// arrows can be played with WASD. The host never sees a remapped key as special:
// it receives an ordinary key event, which keeps the feature free of any host
// protocol change and lets an older host keep working.

type keymapPreset struct {
	Label string
	Rules []string
}

var keymapPresets = []keymapPreset{
	{Label: "CapsLock → Ctrl", Rules: []string{"CapsLock=LeftCtrl"}},
	{Label: "CapsLock → Esc", Rules: []string{"CapsLock=Escape"}},
	{Label: "WASD → 方向键", Rules: []string{"W=Up", "A=Left", "S=Down", "D=Right"}},
	{Label: "方向键 → WASD", Rules: []string{"Up=W", "Left=A", "Down=S", "Right=D"}},
	{Label: "Q → Ctrl", Rules: []string{"Q=LeftCtrl"}},
	{Label: "Alt ↔ Win", Rules: []string{"LeftAlt=LeftWin", "LeftWin=LeftAlt"}},
}

// keymapMenuTip explains why the mapping entry cannot be used; empty means it
// can. The menu and the panel share it so they never disagree.
func (s *Session) keymapMenuTip() string {
	switch {
	case s.Ended:
		return "会话已结束"
	case s.ViewOnly:
		return "仅观看的会话不发送按键，无法映射"
	case s.OnKeymap == nil:
		return "当前会话尚未建立控制通道"
	}
	return ""
}

// askKeymap opens the panel with a copy of the live rules, so editing never
// changes the session until the user applies it.
func (s *Session) askKeymap() {
	if s.keymapMenuTip() != "" {
		return
	}
	s.keymapDraft = append([]string(nil), s.KeymapRules...)
	s.keymapError = ""
	s.keymapOpen = true
}

func (s *Session) closeKeymap() {
	s.keymapOpen = false
	s.keymapDraft = nil
	s.keymapError = ""
}

// keymapNormalized lowercases and trims a rule so " CapsLock=LeftCtrl " and
// "capslock=leftctrl" count as the same mapping.
func keymapNormalized(rule string) string {
	from, to, found := strings.Cut(rule, "=")
	if !found {
		return strings.ToLower(strings.TrimSpace(rule))
	}
	return strings.ToLower(strings.TrimSpace(from)) + "=" + strings.ToLower(strings.TrimSpace(to))
}

// keymapPresetOn reports whether every rule of a preset is already applied.
func keymapPresetOn(rules []string, preset keymapPreset) bool {
	have := make(map[string]bool, len(rules))
	for _, rule := range rules {
		have[keymapNormalized(rule)] = true
	}
	for _, rule := range preset.Rules {
		if !have[keymapNormalized(rule)] {
			return false
		}
	}
	return len(preset.Rules) > 0
}

// keymapToggle adds a whole preset or removes it. A rule already used by another
// preset is replaced instead of duplicated, because two rules with the same
// source key cannot both apply and the keymap parser rejects the file.
func keymapToggle(rules []string, preset keymapPreset) []string {
	if keymapPresetOn(rules, preset) {
		drop := make(map[string]bool, len(preset.Rules))
		for _, rule := range preset.Rules {
			drop[keymapNormalized(rule)] = true
		}
		kept := rules[:0]
		for _, rule := range rules {
			if !drop[keymapNormalized(rule)] {
				kept = append(kept, rule)
			}
		}
		return kept
	}
	out := append([]string(nil), rules...)
	for _, rule := range preset.Rules {
		from := strings.SplitN(keymapNormalized(rule), "=", 2)[0]
		replaced := false
		for i, existing := range out {
			if strings.SplitN(keymapNormalized(existing), "=", 2)[0] == from {
				out[i] = rule
				replaced = true
				break
			}
		}
		if !replaced {
			out = append(out, rule)
		}
	}
	return out
}

// applyKeymap hands the rules to the session, which validates and persists them.
// A rejected table keeps the panel open so the user sees which line failed.
func (s *Session) applyKeymap() {
	if !s.keymapOpen || s.keymapMenuTip() != "" {
		s.closeKeymap()
		return
	}
	rules := append([]string(nil), s.keymapDraft...)
	if err := s.OnKeymap(rules); err != nil {
		s.keymapError = err.Error()
		return
	}
	s.KeymapRules = rules
	s.closeKeymap()
}

func (s *Session) keymapDialog() {
	c := ui.Current()
	open := boolSignal(&s.keymapOpen)
	ui.Watch(open.Get, func(on, _ bool) {
		if !on {
			s.closeKeymap()
		}
	})
	ui.Watch(revision, func(_, _ uint64) {
		if s.keymapOpen && s.keymapMenuTip() != "" {
			s.closeKeymap()
			open.Set(false)
			Refresh()
		}
	})
	ui.DialogBase(open, func(back, panel ui.Element) {
		back.Style(style.Background(style.RGBA(0, 0, 0, .32)))
		panel.Label("按键映射").Style(style.Width(func() float32 { return min(500, max(1, c.Size().Get().Width-32)) }),
			style.Height(func() float32 { return min(420, max(1, c.Size().Get().Height-32)) }),
			style.Radius(8), style.Overflow(style.Clip), style.Background(colWhite))
		revealError := false
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(16), style.Gap(10), style.Align(style.Stretch)).Children(func() {
			peer := func() string { revision(); return s.peerLabel() }
			ui.Text(func() string { return "按键映射 · " + peer() }).Style(style.FontSize(18), style.FontWeight(style.Bold), style.TextColor(colTxt), style.Width(style.Fill), style.NoShrink(true), style.SingleLine(true)).TruncateMiddle().Tooltip(peer)
			body := ui.ScrollView().Key("keymap-body").Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0)).KeepScrollbars(true)
			body.Style(style.Padding(0, 12, 0, 0), style.Gap(10)).Children(func() {
				ui.Text("映射在本机生效：按键在发给对方之前被改写，未列出的按键照原样发送。被控端不需要安装任何东西。").Style(style.FontSize(12), style.TextColor(colTxt2), style.Width(style.Fill))
				ui.Text("选中预设后点「应用」才会生效，只在本次远控发送时改写；同一个源键只能映射到一个目标键。").Style(style.FontSize(12), style.TextColor(colTxt2), style.Width(style.Fill))
				ui.Row().Style(style.Width(style.Fill), style.Wrap(true), style.Gap(6)).Children(func() {
					for _, preset := range keymapPresets {
						ui.DynamicOn(func() bool { revision(); return keymapPresetOn(s.keymapDraft, preset) }, func(on bool) {
							qualityChip(preset.Label, on, true, func() {
								s.keymapDraft = keymapToggle(s.keymapDraft, preset)
								s.keymapError = ""
							})
						})
					}
				})
				ui.Text("当前映射").Style(style.FontSize(11), style.TextColor(colTxt2))
				ui.Text(func() string { revision(); return keymapDraftText(s.keymapDraft) }).Style(style.FontSize(12), style.TextColor(colTxt), style.Width(style.Fill))
				ui.Dynamic(func() {
					revision()
					if s.keymapError != "" {
						msg := ui.Text(s.keymapError).Style(style.FontSize(12), style.TextColor(colQualityError), style.Width(style.Fill))
						// Reveal each rejection once, then let the user scroll back to the presets.
						if revealError {
							msg.ScrollIntoView(ui.ScrollIntoViewOptions{})
							revealError = false
						}
					}
				})
			})
			ui.Row().Style(style.Width(style.Fill), style.NoShrink(true), style.Justify(style.End), style.Align(style.Center), style.Gap(8)).Children(func() {
				accountButton("清空", func() { s.keymapDraft = nil; s.keymapError = "" }, false)
				accountButton("取消", func() { s.closeKeymap() }, false)
				accountButton("应用", func() {
					s.applyKeymap()
					revealError = s.keymapError != ""
				}, true)
			})
		})
	})
}

// keymapDraftText renders the pending rules, saying plainly when nothing is set.
func keymapDraftText(rules []string) string {
	if len(rules) == 0 {
		return "没有映射，所有按键都按原样发送。"
	}
	lines := make([]string, 0, len(rules))
	for _, rule := range rules {
		lines = append(lines, "· "+keymapRuleText(rule))
	}
	return strings.Join(lines, "\n")
}

func keymapRuleText(rule string) string {
	from, to, found := strings.Cut(rule, "=")
	if !found {
		return rule
	}
	return strings.TrimSpace(from) + " → " + strings.TrimSpace(to)
}
