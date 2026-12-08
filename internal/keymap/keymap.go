// Package keymap rewrites the key a controller sends, so a remote game that
// expects arrows can be played with WASD, or CapsLock can reach a host that
// insists on Ctrl. Mapping happens on this side, before the event is queued:
// the host keeps receiving ordinary key events and never learns about it.
package keymap

import (
	"fmt"
	"sort"
	"strings"
)

// Key is a host key: virtual code, set-1 scan code, and the extended flag.
// Scan codes matter because the Windows receiver prefers them over the virtual
// code when both are present.
type Key struct{ VK, Scan, Ext int32 }

// catalog is every key a rule may name. Sources outside it are rejected rather
// than silently ignored: a typo would otherwise look like a mapping that works.
var catalog = map[string]Key{
	"escape":       {0x1b, 0x01, 0},
	"tab":          {0x09, 0x0f, 0},
	"capslock":     {0x14, 0x3a, 0},
	"backspace":    {0x08, 0x0e, 0},
	"enter":        {0x0d, 0x1c, 0},
	"space":        {0x20, 0x39, 0},
	"leftctrl":     {0xa2, 0x1d, 0},
	"rightctrl":    {0xa3, 0x1d, 1},
	"leftshift":    {0xa0, 0x2a, 0},
	"rightshift":   {0xa1, 0x36, 0},
	"leftalt":      {0xa4, 0x38, 0},
	"rightalt":     {0xa5, 0x38, 1},
	"leftwin":      {0x5b, 0x5b, 1},
	"rightwin":     {0x5c, 0x5c, 1},
	"left":         {0x25, 0x4b, 1},
	"up":           {0x26, 0x48, 1},
	"right":        {0x27, 0x4d, 1},
	"down":         {0x28, 0x50, 1},
	"home":         {0x24, 0x47, 1},
	"end":          {0x23, 0x4f, 1},
	"pageup":       {0x21, 0x49, 1},
	"pagedown":     {0x22, 0x51, 1},
	"insert":       {0x2d, 0x52, 1},
	"delete":       {0x2e, 0x53, 1},
	"minus":        {0xbd, 0x0c, 0},
	"equal":        {0xbb, 0x0d, 0},
	"bracketleft":  {0xdb, 0x1a, 0},
	"bracketright": {0xdd, 0x1b, 0},
	"backslash":    {0xdc, 0x2b, 0},
	"semicolon":    {0xba, 0x27, 0},
	"quote":        {0xde, 0x28, 0},
	"backquote":    {0xc0, 0x29, 0},
	"comma":        {0xbc, 0x33, 0},
	"period":       {0xbe, 0x34, 0},
	"slash":        {0xbf, 0x35, 0},
}

// Chinese IME friendly spellings, and the names people actually type.
var aliases = map[string]string{
	"esc": "escape", "del": "delete", "ins": "insert", "return": "enter",
	"pgup": "pageup", "pgdn": "pagedown", "ctrl": "leftctrl", "shift": "leftshift",
	"alt": "leftalt", "win": "leftwin", "caps": "capslock", "spacebar": "space",
}

func init() {
	// Letters, digits and F1-F12 follow the same layout as the sender, so they
	// are generated rather than written out: letters use the 26 scan codes in
	// alphabet order, digits start at scan 0x02 for "1".
	letterScans := [...]int32{0x1e, 0x30, 0x2e, 0x20, 0x12, 0x21, 0x22, 0x23, 0x17, 0x24, 0x25, 0x26, 0x32, 0x31, 0x18, 0x19, 0x10, 0x13, 0x1f, 0x14, 0x16, 0x2f, 0x11, 0x2d, 0x15, 0x2c}
	for i := int32(0); i < 26; i++ {
		catalog[string(rune('a'+i))] = Key{'A' + i, letterScans[i], 0}
	}
	for i := int32(0); i < 10; i++ {
		// "0" sits at scan 0x0b, after "9"; the rest run 0x02..0x0a.
		scan := i + 2
		if i == 9 {
			scan = 0x0b
		}
		catalog[string(rune('0'+i))] = Key{'0' + i, scan, 0}
	}
	functionScans := [...]int32{0x3b, 0x3c, 0x3d, 0x3e, 0x3f, 0x40, 0x41, 0x42, 0x43, 0x44, 0x57, 0x58}
	for i := int32(0); i < 12; i++ {
		catalog[fmt.Sprintf("f%d", i+1)] = Key{0x70 + i, functionScans[i], 0}
	}
}

// Rule is one accepted mapping, kept for display and for saving.
type Rule struct {
	From, To string
	Source   Key
	Target   Key
}

// Table maps source virtual codes to their target key. The zero Table sends
// every key unchanged, which is what a session with no rules must do.
type Table struct {
	index map[int32]Rule
	rules []Rule
}

// Parse reads "From=To" lines. Blank lines and lines starting with # are
// ignored, so a saved file can carry a note. Every rule is checked here: a
// session that cannot apply a mapping must not pretend it did.
func Parse(lines []string) (Table, error) {
	t := Table{}
	for n, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		from, to, found := strings.Cut(line, "=")
		if !found {
			return Table{}, fmt.Errorf("第 %d 行「%s」缺少等号，格式应为 源键=目标键", n+1, line)
		}
		src, ok := lookup(from)
		if !ok {
			return Table{}, fmt.Errorf("第 %d 行「%s」: 不认识的按键「%s」", n+1, line, strings.TrimSpace(from))
		}
		dst, ok := lookup(to)
		if !ok {
			return Table{}, fmt.Errorf("第 %d 行「%s」: 不认识的目标按键「%s」", n+1, line, strings.TrimSpace(to))
		}
		if src == dst {
			return Table{}, fmt.Errorf("第 %d 行「%s」: 源键与目标键相同，这条映射没有作用", n+1, line)
		}
		if t.index != nil {
			if prev, dup := t.index[src.VK]; dup {
				return Table{}, fmt.Errorf("第 %d 行「%s」: 与第 %d 行重复映射同一个源键 %s", n+1, line, n, prev.From)
			}
		} else {
			t.index = map[int32]Rule{}
		}
		r := Rule{From: canonName(from), To: canonName(to), Source: src, Target: dst}
		t.index[src.VK] = r
		t.rules = append(t.rules, r)
	}
	return t, nil
}

func lookup(name string) (Key, bool) {
	key := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(name), " ", ""))
	if full, ok := aliases[key]; ok {
		key = full
	}
	k, ok := catalog[key]
	return k, ok
}

// canonName keeps the saved spelling stable no matter which alias was typed.
func canonName(name string) string {
	key := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(name), " ", ""))
	if full, ok := aliases[key]; ok {
		key = full
	}
	return key
}

// Map returns the key to send in place of k. The second result is false when
// the key passes through untouched; callers rely on that to leave chords and
// unmapped keys byte-identical.
func (t Table) Map(k Key) (Key, bool) {
	if t.index == nil {
		return Key{}, false
	}
	r, ok := t.index[k.VK]
	if !ok {
		return Key{}, false
	}
	return r.Target, true
}

// Len reports how many rules the table holds.
func (t Table) Len() int { return len(t.rules) }

// Rules returns the accepted rules in the order they were parsed.
func (t Table) Rules() []Rule {
	out := make([]Rule, len(t.rules))
	copy(out, t.rules)
	return out
}

// Lines renders the table back into the saved format.
func (t Table) Lines() []string {
	lines := make([]string, 0, len(t.rules))
	for _, r := range t.rules {
		lines = append(lines, r.From+"="+r.To)
	}
	sort.SliceStable(lines, func(i, j int) bool { return lines[i] < lines[j] })
	return lines
}
