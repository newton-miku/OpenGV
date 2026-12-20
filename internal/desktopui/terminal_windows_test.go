package desktopui

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestTerminalManagerDPIAndEndingWhileRenaming(t *testing.T) {
	rows := []TerminalSession{{ID: "1", Name: "session1", CreatedAt: time.Date(2026, 12, 19, 20, 30, 0, 0, time.Local)}}
	m := &TerminalManager{DeviceName: "测试设备", Connected: true, OnCreate: func() {}, OnOpen: func(string) { t.Fatal("unexpected open") }, OnEnd: func(string) { t.Fatal("unexpected end") }}
	m.Snapshot = func() { m.Sessions = slices.Clone(rows) }
	m.OnRename = func(id, name string) {
		if id != "1" || name != "终端一" {
			t.Fatalf("rename %q to %q", id, name)
		}
		rows[0].Name = name
	}
	w := newTestWindow(t, m.View, 680, 480)
	w.SetScale(1.5)
	w.Frame()
	create, ok := w.Find("创建新的终端会话")
	open, hasOpen := w.Find("打开终端")
	if !ok || !hasOpen || create.X != 508 || create.Y != 64 || create.W != 152 || open.Y != 132 || open.W != 88 ||
		!w.HasExactText("2026-12-19 20:30") || w.Image().Bounds().Dx() != 1020 {
		t.Fatalf("150%% layout: create=%+v open=%+v", create, open)
	}
	if err := w.Click("更多操作"); err != nil {
		t.Fatal(err)
	}
	if err := w.chooseMenuItem("重命名"); err != nil {
		t.Fatal(err)
	}
	w.Type("终端")
	rows[0].Ending = true
	w.refresh()
	if !w.Focused("会话名称") || !w.HasText("正在结束") || w.HasExactText("打开终端") {
		t.Fatalf("ending card still actionable or lost draft: %q", w.Texts())
	}
	rows[0].Ending, rows[0].Ended = false, true
	w.refresh()
	w.Type("一")
	w.Key(0, ui.KeyEnter)
	if !w.HasExactText("终端一") || !w.HasExactText("已结束") || w.HasText("重命名会话") {
		t.Fatalf("rename after exit: %q", w.Texts())
	}
	m.DeviceName = strings.Repeat("很长的名称", 20)
	rows[0] = TerminalSession{ID: "2", Name: strings.Repeat("汉", 48)}
	m.Connected = false
	w.Resize(480, 300)
	w.refresh()
	for _, label := range []string{"打开终端", "创建新的终端会话"} {
		btn, ok := w.AccessByRole(ui.RoleButton, label)
		if !ok || !btn.Disabled || btn.Bounds.X+btn.Bounds.W > 480 {
			t.Fatalf("disconnected at min size: %q %+v", label, btn)
		}
	}
}

func TestTerminalCompositionCommitAndCopyIsolation(t *testing.T) {
	var sent []string
	term := &Terminal{Partial: "PS> ", CursorVisible: true, CursorColumn: 4, OnInput: func(text string) bool { sent = append(sent, text); return true }}
	w := newTestWindow(t, term.View, 480, 160)
	w.SetClipboard("不应发送")
	w.Compose("zhong", 5)
	w.Key(ui.Ctrl, ui.KeyV)
	w.Key(ui.Ctrl, ui.KeyC)
	w.Key(0, ui.KeyEnter)
	w.Type("中文🌙")
	w.Key(ui.Ctrl, ui.KeyInsert)
	w.Key(ui.Ctrl|ui.Shift, ui.KeyC)
	w.Type("a\rb")
	w.Type("\x1b[31m")
	w.SetClipboard("多行\u2028粘贴")
	w.Key(ui.Ctrl|ui.Shift, ui.KeyV)
	if !slices.Equal(sent, []string{"中文🌙"}) {
		t.Fatalf("IME input leaked or was duplicated: %q", sent)
	}
	w.Compose("ni", 2)
	w.Scroll(ui.Point{X: 20, Y: 8}, 0, -terminalLineHeight)
	w.Frame()
	if !w.HasExactText("[copy mode]") || !w.HasExactText("[0/0]") {
		t.Fatalf("short screen copy badge missing: %q", w.Texts())
	}
	term.Partial = "中文🌙新增"
	w.refresh()
	w.Type("禁止")
	w.Key(0, ui.KeyEnter)
	if w.HasText("新增") || len(sent) != 1 {
		t.Fatalf("changed during copy: %q %q", w.Texts(), sent)
	}
	w.Key(0, ui.KeyEscape)
	w.Key(0, ui.KeyEnter)
	if !slices.Equal(sent, []string{"中文🌙", "\r"}) || w.HasText("[copy mode]") || !w.HasExactText(term.Partial) {
		t.Fatalf("resume lost focus or kept marked text: %q %q", sent, w.Texts())
	}
}

func TestTerminalCopyChineseSelectionShortcuts(t *testing.T) {
	term := &Terminal{Lines: []string{"中文输出"}, Partial: "PS>", OnInput: func(text string) bool { t.Fatalf("copy sent %q", text); return false }}
	w := newTestWindow(t, term.View, 480, 160)
	w.Drag(ui.Point{X: 0, Y: 8}, ui.Point{X: 100, Y: 8})
	term.Lines[0] = "新内容"
	term.Status = "会话已结束"
	w.refresh()
	for _, k := range []ui.KeyEvent{{Mods: ui.Ctrl | ui.Shift, Key: ui.KeyC}, {Mods: ui.Ctrl, Key: ui.KeyInsert}, {Mods: ui.Ctrl, Key: ui.KeyC}} {
		w.SetClipboard("")
		w.Key(k.Mods, k.Key)
		if w.Clipboard() != "中文输出" || !w.HasExactText("[copy mode]") {
			t.Fatalf("clipboard %q after %+v", w.Clipboard(), k)
		}
	}
	w.Key(0, ui.KeyEscape)
	if !w.HasText("新内容") || w.HasText("[copy mode]") {
		t.Fatal("final snapshot was not restored")
	}
}

func TestTerminalLinePasteRejectsControls(t *testing.T) {
	term := &Terminal{OnSubmit: func() { t.Fatal("paste submitted") }}
	w := newTestWindow(t, term.View, 480, 160)
	w.Type("草稿")
	for _, s := range []string{"另起\r\n一行", "\x03", "a\u2029b"} {
		w.SetClipboard(s)
		w.Key(ui.Ctrl, ui.KeyV)
	}
	w.SetClipboard(" 中文")
	w.Key(ui.Ctrl, ui.KeyV)
	if term.Input != "草稿 中文" {
		t.Fatalf("draft after paste: %q", term.Input)
	}
}
