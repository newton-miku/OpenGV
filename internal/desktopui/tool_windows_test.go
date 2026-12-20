package desktopui

import (
	"fmt"
	"image/color"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestTerminalManagerWindowAndSessionActions(t *testing.T) {
	const id = "042"
	var actions []string
	record := func(op string) func() { return func() { actions = append(actions, op) } }
	m := &TerminalManager{
		Window:     WindowControls{Minimize: record("min"), Close: record("close")},
		DeviceName: "测试设备", Connected: true,
		Sessions: []TerminalSession{{ID: id, Name: "session1", CreatedAt: time.Date(2026, 12, 19, 20, 30, 0, 0, time.Local)}},
		OnCreate: record("create"),
		OnOpen:   func(id string) { record("open:" + id)() },
		OnEnd:    func(id string) { record("end:" + id)() },
		OnRemove: func(id string) { record("remove:" + id)() },
	}
	w := newTestWindow(t, m.View, 680, 480)
	for _, label := range []string{"终端远控", "测试设备", "已连接", "session1", "2026-12-19 20:30"} {
		if !w.HasExactText(label) {
			t.Fatalf("missing %q in %q", label, w.Texts())
		}
	}
	if w.HasText("最大化") || w.HasText("终端输入") || w.HasText("已结束") {
		t.Fatalf("unexpected manager controls: %q", w.Texts())
	}
	create, ok := w.Find("创建新的终端会话")
	open, found := w.Find("打开终端")
	if !ok || !found || create.X != 508 || create.Y != 64 || create.H != 32 || open.Y != 132 || open.H != 24 {
		t.Fatalf("manager layout: create=%+v open=%+v", create, open)
	}
	w.Drag(ui.Point{X: 200, Y: 20}, ui.Point{X: 300, Y: 36})
	if w.WindowDrags() == 0 {
		t.Fatal("title did not start a window drag")
	}
	click := func(label string) {
		t.Helper()
		if err := w.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	click("最小化")
	click("创建新的终端会话")
	click("打开终端")
	click("更多操作")
	if err := w.chooseMenuItem("结束会话"); err != nil {
		t.Fatal(err)
	}
	m.Sessions[0].Ended = true
	w.refresh()
	if w.HasText("打开终端") || !w.HasText("已结束") {
		t.Fatalf("ended session still actionable: %q", w.Texts())
	}
	click("更多操作")
	if err := w.chooseMenuItem("移除记录"); err != nil {
		t.Fatal(err)
	}
	click("关闭")
	if want := []string{"min", "create", "open:" + id, "end:" + id, "remove:" + id, "close"}; !slices.Equal(actions, want) {
		t.Fatalf("actions=%q, want %q", actions, want)
	}
}

func TestTerminalManagerRenameLocalAlias(t *testing.T) {
	sessions := []TerminalSession{{ID: "084", Name: "session1"}}
	var renamed []string
	m := &TerminalManager{}
	m.Snapshot = func() { m.Sessions = slices.Clone(sessions) }
	m.OnRename = func(id, name string) {
		renamed = append(renamed, id+":"+name)
		sessions[0].Name = name
	}
	w := newTestWindow(t, m.View, 680, 480)
	edit := func() {
		t.Helper()
		if err := w.Click("更多操作"); err != nil {
			t.Fatal(err)
		}
		if err := w.chooseMenuItem("重命名"); err != nil {
			t.Fatal(err)
		}
		if !w.Focused("会话名称") {
			t.Fatalf("alias editor not focused: %q", w.Texts())
		}
	}
	edit()
	w.Type("    ")
	w.Key(0, ui.KeyEnter)
	if n, ok := w.AccessByRole(ui.RoleButton, "确定"); !ok || !n.Disabled || len(renamed) != 0 {
		t.Fatalf("accepted empty alias: %q, %q", renamed, w.Texts())
	}
	w.Key(0, ui.KeyEscape)
	if w.HasText("重命名会话") || !w.HasText("session1") {
		t.Fatalf("escape: %q", w.Texts())
	}
	edit()
	w.Type("  开发")
	w.refresh()
	w.Type("环境 ")
	w.Key(0, ui.KeyEnter)
	if !slices.Equal(renamed, []string{"084:开发环境"}) || !w.HasText("开发环境") || w.HasText("重命名会话") {
		t.Fatalf("rename: %q, %q", renamed, w.Texts())
	}
	sessions[0].Ended = true
	w.refresh()
	edit()
	w.Type("stale")
	sessions = []TerminalSession{{ID: "085", Name: "session2"}}
	w.refresh()
	if w.HasText("重命名会话") || !w.HasText("session2") || len(renamed) != 1 {
		t.Fatalf("stale alias editor: %q, %q", renamed, w.Texts())
	}
}

func TestTerminalManagerSnapshotAndLimits(t *testing.T) {
	m := &TerminalManager{}
	connected, canCreate := false, false
	var sessions []TerminalSession
	m.Snapshot = func() {
		m.Connected, m.Sessions = connected, sessions
		m.OnCreate = nil
		if canCreate {
			m.OnCreate = func() {}
		}
	}
	w := newTestWindow(t, m.View, 680, 480)
	disabled := func() bool {
		t.Helper()
		n, ok := w.AccessByRole(ui.RoleButton, "创建新的终端会话")
		if !ok {
			t.Fatalf("no create action: %q", w.Texts())
		}
		return n.Disabled
	}
	if !w.HasText("暂无终端会话") || w.HasText("session1") || w.HasText("已连接") || !disabled() {
		t.Fatalf("unexpected initial state: %q", w.Texts())
	}
	connected, canCreate = true, true
	sessions = []TerminalSession{{ID: "1", Name: "真实会话"}}
	w.refresh()
	if !w.HasText("真实会话") || w.HasText("0001-") || !w.HasText("已连接") || disabled() {
		t.Fatalf("connected: %q", w.Texts())
	}
	for i := 2; i <= 4; i++ {
		sessions = append(sessions, TerminalSession{ID: fmt.Sprint(i), Name: fmt.Sprintf("session%d", i)})
	}
	canCreate, m.Status = false, "已达上限"
	w.refresh()
	if !disabled() || !w.HasText("已达上限") || !w.HasText("session4") {
		t.Fatalf("limit: %q", w.Texts())
	}
	connected, canCreate, m.Status = false, true, "连接已断开"
	w.refresh()
	if !disabled() || w.HasText("已连接") || !w.HasText(m.Status) {
		t.Fatalf("disconnected: %q", w.Texts())
	}
}

func TestTerminalRemoteOnlyAndIdlePrompt(t *testing.T) {
	term := &Terminal{Title: "session1", Status: "已连接", OnClose: func() {}, OnSubmit: func() {}}
	w := newTestWindow(t, term.View, 640, 240)
	for _, fake := range []string{"PS ", ">", "等待", "发送", "关闭", "已连接", term.Title, "[copy mode]"} {
		if w.HasText(fake) {
			t.Fatalf("non-host output %q: %q", fake, w.Texts())
		}
	}
	if got := w.Image().RGBAAt(320, 220); got != (color.RGBA{12, 12, 12, 255}) {
		t.Fatalf("background=%v", got)
	}
	term.Partial = "PS C:\\用户\\测试> "
	w.refresh()
	field, ok := w.Find("终端输入")
	if !ok || !w.HasText(term.Partial) || field.X < 84 || field.Y != 0 || field.H != terminalLineHeight || !w.Focused("终端输入") {
		t.Fatalf("prompt/input not inline: %+v, texts=%q", field, w.Texts())
	}
	term.Lines = []string{"中文", "", "\xd6\xd0\xce\xc4"}
	w.refresh()
	after, _ := w.Find("终端输入")
	if !w.HasText("中文\n\n中文\n"+term.Partial) || after.X != field.X || after.Y != 3*terminalLineHeight || term.Lines[2] != "\xd6\xd0\xce\xc4" {
		t.Fatalf("output not preserved: %+v %q", after, w.Texts())
	}
	term.Partial = ""
	w.refresh()
	field, _ = w.Find("终端输入")
	if field.X != 0 || field.Y != after.Y {
		t.Fatalf("editor must follow a trailing newline: %+v", field)
	}
}

func TestTerminalPromptWhitespaceAndWrap(t *testing.T) {
	var cols int
	term := &Terminal{Partial: "PS>", OnResize: func(c, _ int) { cols = c }, OnSubmit: func() {}}
	w := newTestWindow(t, term.View, 320, 160)
	field := func(partial string) ui.Rect {
		t.Helper()
		term.Partial = partial
		w.refresh()
		r, ok := w.Find("终端输入")
		if !ok || !w.Focused("终端输入") {
			t.Fatalf("missing editor for %q", partial)
		}
		return r
	}
	single := field("x")
	if single.X < 6 || cols < 10 {
		t.Fatalf("invalid cell size: %+v, %d columns", single, cols)
	}
	if a, b := field("PS>  "), field("PS>xx"); a.X != b.X || a.Y != 0 {
		t.Fatalf("trailing prompt spaces dropped: %+v vs %+v", a, b)
	}
	if a := field(strings.Repeat("x", cols)); a.X != 0 || a.Y != terminalLineHeight {
		t.Fatalf("no room for caret: %+v", a)
	}
	if a, b := field(strings.Repeat("x", cols)+"x "), field("xx"); a.X != b.X || a.Y != terminalLineHeight {
		t.Fatalf("wrapped prompt: %+v vs %+v", a, b)
	}
}

func TestTerminalSubmitIMEAndHistory(t *testing.T) {
	var submitted []string
	term := &Terminal{Partial: "X> "}
	term.OnSubmit = func() {
		submitted = append(submitted, term.Input)
		term.Input = ""
	}
	w := newTestWindow(t, term.View, 480, 192)
	w.Type("echo ")
	w.Compose("zhong", 5)
	term.Lines = []string{"异步输出"}
	w.refresh()
	w.Key(0, ui.KeyEnter)
	if len(submitted) != 0 || term.Input != "echo " {
		t.Fatalf("IME prematurely submitted: %q, %q", submitted, term.Input)
	}
	w.Type("中文")
	w.Key(0, ui.KeyEnter)
	if !slices.Equal(submitted, []string{"echo 中文"}) || term.Input != "" || w.HasText("echo 中文") {
		t.Fatalf("submit/echo: submitted=%q input=%q texts=%q", submitted, term.Input, w.Texts())
	}
	w.Type("dir")
	w.Key(0, ui.KeyEnter)
	w.Type("草稿")
	for i, step := range []struct {
		key  ui.Key
		want string
	}{
		{ui.KeyUp, "dir"}, {ui.KeyUp, "echo 中文"}, {ui.KeyUp, "echo 中文"},
		{ui.KeyDown, "dir"}, {ui.KeyDown, "草稿"}, {ui.KeyDown, "草稿"},
	} {
		w.Key(0, step.key)
		if term.Input != step.want {
			t.Fatalf("history step %d: %q, want %q", i, term.Input, step.want)
		}
	}
	w.Key(0, ui.KeyUp)
	w.Type(" -Force")
	if term.Input != "dir -Force" {
		t.Fatalf("history caret position: %q", term.Input)
	}
}

func TestTerminalInterruptAndCopyPrecedence(t *testing.T) {
	var interrupts int
	term := &Terminal{
		Lines: []string{"远程输出"}, Partial: "host> ",
		OnSubmit:    func() { t.Fatal("unexpected submit") },
		OnInterrupt: func() { interrupts++ },
	}
	w := newTestWindow(t, term.View, 480, 160)
	w.Type("草稿")
	w.Key(ui.Ctrl, ui.KeyA)
	w.Key(ui.Ctrl, ui.KeyC)
	if interrupts != 0 || w.Clipboard() != "草稿" {
		t.Fatalf("editor selection: interrupts=%d clipboard=%q", interrupts, w.Clipboard())
	}
	w.Key(0, ui.KeyEnd)
	w.Key(ui.Ctrl, ui.KeyC)
	if interrupts != 1 || term.Input != "草稿" || w.HasText("^C") {
		t.Fatalf("interrupt: %d input=%q output=%q", interrupts, term.Input, w.Texts())
	}
	w.Drag(ui.Point{X: 0, Y: 8}, ui.Point{X: 100, Y: 8})
	w.Key(ui.Ctrl, ui.KeyC)
	if interrupts != 1 || w.Clipboard() != "远程输出" {
		t.Fatalf("output selection: interrupts=%d clipboard=%q", interrupts, w.Clipboard())
	}
	w.Key(0, ui.KeyEscape)
	term.Lines = make([]string, 30)
	w.refresh()
	w.Key(0, ui.KeyPageUp)
	w.Key(ui.Ctrl, ui.KeyC)
	if interrupts != 2 || !w.HasText("[copy mode]") {
		t.Fatalf("scrollback without selection: interrupts=%d output=%q", interrupts, w.Texts())
	}
}

func TestTerminalReadOnlySnapshots(t *testing.T) {
	status := "未连接"
	calls := 0
	fn := func() { calls++ }
	submit := fn
	term := &Terminal{OnInterrupt: fn, History: []string{"old"}}
	term.Snapshot = func() {
		term.Status, term.OnSubmit = status, submit
		term.Lines, term.Partial = []string{"真实输出"}, "host> "
	}
	w := newTestWindow(t, term.View, 480, 160)
	check := func(draft string) {
		t.Helper()
		n, ok := w.AccessByRole(ui.RoleTextField, "终端输入")
		if !ok || !n.ReadOnly || status != "" && !w.HasText(status) {
			t.Fatalf("not read-only: status=%q field=%+v texts=%q", status, n, w.Texts())
		}
		w.Type("x")
		w.Key(0, ui.KeyUp)
		w.Key(0, ui.KeyEnter)
		w.Key(ui.Ctrl, ui.KeyC)
		if calls != 0 || term.Input != draft || !slices.Equal(term.History, []string{"old"}) {
			t.Fatalf("input accepted: calls=%d input=%q history=%q", calls, term.Input, term.History)
		}
	}
	check("")
	status, submit = "", nil
	w.refresh()
	check("")
	status, submit = "已连接", fn
	w.refresh()
	w.Type("待输入")
	if term.Input != "待输入" || w.HasText("已连接") || w.HasText("未连接") {
		t.Fatalf("reconnect: input=%q texts=%q", term.Input, w.Texts())
	}
	status = "会话已结束"
	w.refresh()
	check("待输入")
	w.Drag(ui.Point{X: 0, Y: 8}, ui.Point{X: 80, Y: 8})
	w.Key(ui.Ctrl, ui.KeyA)
	w.Key(ui.Ctrl, ui.KeyC)
	if w.Clipboard() != "真实输出\nhost> " || calls != 0 {
		t.Fatalf("should still copy only remote output: %q, calls=%d", w.Clipboard(), calls)
	}
}

func TestTerminalFirstSnapshotAndReopen(t *testing.T) {
	lines := make([]string, 40)
	lines[39] = "最后一行"
	var history []string
	open := func(t *testing.T) (*testWindow, *Terminal) {
		term := &Terminal{}
		term.Snapshot = func() {
			term.Lines, term.Partial, term.History = lines, "远端> ", slices.Clone(history)
			term.OnSubmit = func() { term.Input = "" }
			term.OnHistory = func(cmd string) { history = append(history, cmd) }
		}
		w := newTestWindow(t, term.View, 480, 160)
		field, ok := w.Find("终端输入")
		if !ok || field.X < 36 || field.Y != 9*terminalLineHeight || !w.HasText(lines[len(lines)-1]+"\n远端> ") ||
			w.HasText("[copy mode]") || !w.Focused("终端输入") {
			t.Fatalf("bad initial snapshot: field=%+v texts=%q", field, w.Texts())
		}
		return w, term
	}
	t.Run("close in copy mode", func(t *testing.T) {
		w, _ := open(t)
		w.Type("历史命令")
		w.Key(0, ui.KeyEnter)
		w.Key(0, ui.KeyPageUp)
		if !w.HasText("[copy mode]") {
			t.Fatal("not in copy mode")
		}
	})
	lines = append(lines, "关闭期间的输出")
	w, term := open(t)
	w.Key(0, ui.KeyUp)
	if term.Input != "历史命令" {
		t.Fatalf("missing session history after reopening: %q", term.Input)
	}
	other := &Terminal{OnSubmit: func() {}}
	sibling := newTestWindow(t, other.View, 480, 160)
	sibling.Key(0, ui.KeyUp)
	if other.Input != "" || sibling.HasText("历史命令") {
		t.Fatal("history leaked to another session")
	}
}

func TestTerminalControllerHistoryAndResize(t *testing.T) {
	var grids [][2]int
	var history []string
	resize := func(cols, rows int) { grids = append(grids, [2]int{cols, rows}) }
	term := &Terminal{
		OnHistory: func(command string) { history = append(history, command) },
	}
	term.Snapshot = func() {
		term.History = slices.Clone(history)
		term.OnResize = resize
	}
	term.OnSubmit = func() { term.Input = "" }
	w := newTestWindow(t, term.View, 640, 320)
	w.refresh()
	w.Resize(640, 321)
	if len(grids) != 1 || grids[0][0] < 70 || grids[0][0] > 90 || grids[0][1] != 20 {
		t.Fatalf("unexpected initial grids %v", grids)
	}
	w.Resize(800, 400)
	if len(grids) != 2 || grids[1][0] <= grids[0][0] || grids[1][1] != 25 {
		t.Fatalf("resized grids %v", grids)
	}
	resize = nil
	w.refresh()
	w.Resize(640, 320)
	resize = func(cols, rows int) { grids = append(grids, [2]int{cols, rows}) }
	w.refresh()
	if len(grids) != 3 || grids[2] != grids[0] {
		t.Fatalf("grid not published when callback became available: %v", grids)
	}
	w.Type("  测试  ")
	w.Key(0, ui.KeyEnter)
	w.Key(0, ui.KeyUp)
	if !slices.Equal(history, []string{"  测试  "}) || term.Input != history[0] {
		t.Fatalf("controller history %q input %q", history, term.Input)
	}
}

func TestTerminalLocalHistoryBoundAndBlankEnter(t *testing.T) {
	term := &Terminal{History: make([]string, terminalHistoryLimit)}
	for i := range term.History {
		term.History[i] = fmt.Sprint(i)
	}
	var submits []string
	term.OnSubmit = func() {
		submits = append(submits, term.Input)
		term.Input = ""
	}
	w := newTestWindow(t, term.View, 480, 160)
	w.Key(0, ui.KeyEnter)
	w.Type("  ")
	w.Key(0, ui.KeyEnter)
	w.Type("next")
	w.Key(0, ui.KeyEnter)
	if !slices.Equal(submits, []string{"", "  ", "next"}) || len(term.History) != terminalHistoryLimit ||
		term.History[0] != "1" || term.History[terminalHistoryLimit-1] != "next" {
		t.Fatalf("submits=%q history=%q", submits, term.History)
	}
}

func TestTerminalScrollbackCopyAndResume(t *testing.T) {
	var submits int
	term := &Terminal{Partial: "remote> ", OnSubmit: func() { submits++ }}
	for i := 0; i < 64; i++ {
		term.Lines = append(term.Lines, fmt.Sprintf("line-%02d", i))
	}
	w := newTestWindow(t, term.View, 480, 10*terminalLineHeight)
	w.Type("draft")
	old := strings.Join(term.Lines, "\n") + "\n" + term.Partial
	start, ok := w.Find(old)
	if !ok || start.Y != -55*terminalLineHeight || w.HasText("[copy mode]") {
		t.Fatalf("not following tail: %+v, %q", start, w.Texts())
	}
	w.Scroll(ui.Point{X: 40, Y: 60}, 0, -3*terminalLineHeight)
	w.Frame()
	scrolled, _ := w.Find(old)
	if scrolled.Y != start.Y+3*terminalLineHeight || !w.HasText("[copy mode]") || !w.HasText("[3/55]") {
		t.Fatalf("bad scroll position: %+v %q", scrolled, w.Texts())
	}
	w.Key(0, ui.KeyHome)
	w.Frame()
	if r, _ := w.Find(old); r.Y != 0 || !w.HasText("[55/55]") {
		t.Fatalf("home: %+v %q", r, w.Texts())
	}
	w.Key(ui.Ctrl, ui.KeyA)
	term.Lines = append(term.Lines, "later")
	w.refresh()
	w.Key(ui.Ctrl, ui.KeyC)
	w.Key(0, ui.KeyEnter)
	if w.Clipboard() != old || submits != 0 || term.Input != "draft" {
		t.Fatalf("bad selection/submit: %q, submits=%d input=%q", w.Clipboard(), submits, term.Input)
	}
	w.Key(0, ui.KeyEscape)
	field, _ := w.Find("终端输入")
	if w.HasText("[copy mode]") || !w.HasText("later") || !w.Focused("终端输入") || field.Y != 9*terminalLineHeight {
		t.Fatalf("escape failed: %+v %q", field, w.Texts())
	}
	w.Key(0, ui.KeyPageUp)
	if !w.HasText("[copy mode]") {
		t.Fatal("PageUp did not enter copy mode")
	}
	w.Key(0, ui.KeyEnd)
	if w.HasText("[copy mode]") || !w.Focused("终端输入") {
		t.Fatal("End did not exit copy mode")
	}
}

func TestTerminalSelectWithoutScroll(t *testing.T) {
	term := &Terminal{Lines: []string{"远程输出"}, Partial: "remote> ", OnSubmit: func() {}}
	w := newTestWindow(t, term.View, 480, 160)
	w.Drag(ui.Point{X: 0, Y: 8}, ui.Point{X: 100, Y: 8})
	w.Key(ui.Ctrl, ui.KeyC)
	if !w.HasText("[0/0]") || !w.HasText("[copy mode]") || w.Clipboard() != "远程输出" {
		t.Fatalf("selection: %q clipboard=%q", w.Texts(), w.Clipboard())
	}
	if err := w.Click("退出复制模式"); err != nil {
		t.Fatal(err)
	}
	w.ClickAt(ui.Point{X: 180, Y: 96})
	w.Type("ok")
	if w.HasText("[copy mode]") || term.Input != "ok" {
		t.Fatalf("resume input=%q texts=%q", term.Input, w.Texts())
	}
}

func TestTerminalImmediateTextAndIME(t *testing.T) {
	var sent []string
	term := &Terminal{
		Input: "行模式草稿", History: []string{"old"},
		OnSubmit:  func() { t.Fatal("line editor submit in immediate mode") },
		OnHistory: func(string) { t.Fatal("immediate input persisted in history") },
	}
	term.Snapshot = func() {
		term.OnInput = func(text string) bool {
			sent = append(sent, text)
			return text != "rejected"
		}
	}
	w := newTestWindow(t, term.View, 480, 160)
	client := w.TextInputState().Client
	if client == nil || !w.Focused("终端输入") || w.HasText(term.Input) {
		t.Fatalf("no immediate input on first frame: %q", w.Texts())
	}
	w.Key(0, ui.KeyA)
	w.Type("a")
	w.Key(0, ui.KeySpace)
	w.Type(" ")
	w.Compose("zhong", 5)
	term.Partial = "远端内容"
	w.refresh()
	w.Key(0, ui.KeyDown)
	w.Key(0, ui.KeyEnter)
	if _, marked := client.MarkedRange(); !marked || !slices.Equal(sent, []string{"a", " "}) || w.HasText("zhong") {
		t.Fatalf("preedit leaked or was lost on redraw: marked=%t sent=%q texts=%q", marked, sent, w.Texts())
	}
	w.Type("中文🌙")
	w.Compose("cancel", 6)
	w.Compose("", 0)
	w.Type("rejected")
	w.Key(0, ui.KeyEnter)
	w.Type("local-only-input")
	if !slices.Equal(sent, []string{"a", " ", "中文🌙", "rejected", "\r", "local-only-input"}) {
		t.Fatalf("duplicate, lost, or retried input: %q", sent)
	}
	if term.Input != "行模式草稿" || !slices.Equal(term.History, []string{"old"}) || w.HasText("中文") ||
		w.HasText("local-only-input") || w.HasText("rejected") || !w.HasText(term.Partial) {
		t.Fatalf("unexpected echo or stored input: %q %q %q", w.Texts(), term.Input, term.History)
	}
	if text, _ := client.TextForRange(ui.TextInputRange{End: 1000}); text != "" || client.Selection().Caret() != 0 {
		t.Fatalf("committed input exposed to IME: %q", text)
	}
	term.Partial = "远端内容中文🌙"
	w.refresh()
	if !w.HasExactText(term.Partial) {
		t.Fatalf("remote echo missing: %q", w.Texts())
	}
}

func TestTerminalImmediateKeysAndPaste(t *testing.T) {
	var sent []string
	term := &Terminal{OnInput: func(s string) bool { sent = append(sent, s); return true }}
	w := newTestWindow(t, term.View, 480, 160)
	for _, step := range []struct {
		mods ui.Modifiers
		key  ui.Key
		want string
	}{
		{0, ui.KeyUp, "\x1b[A"}, {0, ui.KeyDown, "\x1b[B"},
		{0, ui.KeyRight, "\x1b[C"}, {0, ui.KeyLeft, "\x1b[D"},
		{0, ui.KeyTab, "\t"}, {ui.Shift, ui.KeyTab, "\x1b[Z"},
		{0, ui.KeyEnter, "\r"}, {0, ui.KeyEscape, "\x1b"},
		{0, ui.KeyBackspace, "\x7f"}, {0, ui.KeyDelete, "\x1b[3~"},
		{0, ui.KeyHome, "\x1b[H"}, {0, ui.KeyEnd, "\x1b[F"},
		{ui.Ctrl, ui.KeyLeft, "\x1b[1;5D"}, {ui.Shift, ui.KeyRight, "\x1b[1;2C"},
		{ui.Ctrl, ui.KeyDelete, "\x1b[3;5~"}, {ui.Ctrl, ui.KeyL, "\x0c"},
		{ui.Ctrl, ui.KeyC, "\x03"},
	} {
		sent = nil
		w.Key(step.mods, step.key)
		if !slices.Equal(sent, []string{step.want}) || !w.Focused("终端输入") {
			t.Fatalf("%d+%d: sent=%q, want %q", step.mods, step.key, sent, step.want)
		}
	}
	sent = nil
	w.Key(ui.Alt, ui.KeyF4)
	w.Key(ui.Ctrl|ui.Alt, ui.KeyA)
	w.Key(0, ui.KeyPageUp)
	w.SetClipboard("粘贴 内容")
	w.Key(ui.Ctrl, ui.KeyV)
	w.SetClipboard("unsafe\r\n")
	w.Key(ui.Shift, ui.KeyInsert)
	w.SetClipboard("\x1b[A")
	w.Key(ui.Ctrl, ui.KeyV)
	if !slices.Equal(sent, []string{"粘贴 内容"}) || w.HasText("[copy mode]") || term.Input != "" || len(term.History) != 0 {
		t.Fatalf("paste/system shortcut: %q %q", sent, w.Texts())
	}
}

func TestTerminalImmediateCursorAndScrollback(t *testing.T) {
	const rows = 10
	term := &Terminal{
		Lines: make([]string, 30), Partial: "中文> ",
		CursorColumn: 6, CursorRow: 30, CursorVisible: true,
		OnInput: func(s string) bool { t.Fatalf("unexpected input %q", s); return false },
	}
	// A pre-wrapped VT row should never turn into multiple local rows.
	term.Lines[24] = strings.Repeat("x", 100)
	w := newTestWindow(t, term.View, 480, rows*terminalLineHeight)
	caret, ok := w.TextCaret()
	if !ok || caret.W < 5 || caret.X != 6*caret.W || caret.H != terminalLineHeight || caret.Y != (rows-1)*terminalLineHeight {
		t.Fatalf("IME not at remote cursor: %+v, active=%t", caret, ok)
	}
	background := color.RGBA{12, 12, 12, 255}
	pixel := func(r ui.Rect) color.RGBA { return w.Image().RGBAAt(int(r.X+2), int(r.Y+4)) }
	if pixel(caret) == background {
		t.Fatal("visible cursor not painted")
	}
	term.CursorColumn, term.CursorRow = 7, 23
	w.refresh()
	moved, ok := w.TextCaret()
	if !ok || moved.X != 7*caret.W || moved.Y != 2*terminalLineHeight || pixel(moved) == background || pixel(caret) != background {
		t.Fatalf("cursor did not move on unchanged output: %+v (was %+v)", moved, caret)
	}
	term.CursorVisible = false
	w.refresh()
	if _, ok := w.TextCaret(); !ok || pixel(moved) != background {
		t.Fatal("hidden cursor still painted or stopped IME")
	}
	term.CursorVisible = true
	w.refresh()
	w.Scroll(ui.Point{X: 30, Y: 80}, 0, -3*terminalLineHeight)
	w.Frame()
	if !w.HasText("[3/21]") || pixel(ui.Rect{X: moved.X, Y: 5 * terminalLineHeight}) != background {
		t.Fatalf("cursor in history or VT row wrapped: %q", w.Texts())
	}
	term.Lines = append(term.Lines, "新输出")
	term.CursorRow = len(term.Lines)
	w.refresh()
	if w.HasText("新输出") {
		t.Fatal("scrollback changed while frozen")
	}
	w.Key(0, ui.KeyEscape)
	if next, ok := w.TextCaret(); !ok || next.Y != caret.Y || next.X != moved.X || !w.HasText("新输出") || w.HasText("[copy mode]") {
		t.Fatalf("cursor after scrollback: %+v, %q", next, w.Texts())
	}
}

func TestTerminalImmediateSelectionAndInterrupt(t *testing.T) {
	var sent []string
	var interrupts int
	term := &Terminal{
		Lines: []string{"远程输出"}, Partial: "remote> ",
		CursorVisible: true, CursorRow: 0, CursorColumn: 0,
		OnInput:     func(s string) bool { sent = append(sent, s); return true },
		OnInterrupt: func() { interrupts++ },
	}
	w := newTestWindow(t, term.View, 480, 160)
	w.Key(ui.Ctrl, ui.KeyC)
	w.Drag(ui.Point{X: 1, Y: 8}, ui.Point{X: 100, Y: 8})
	w.Key(ui.Ctrl, ui.KeyC)
	w.Key(0, ui.KeyTab)
	w.Key(0, ui.KeyEnter)
	w.Key(ui.Ctrl, ui.KeyV)
	w.Type("ignored")
	if w.Clipboard() != "远程输出" || !w.HasText("[0/0]") || interrupts != 1 || len(sent) != 0 {
		t.Fatalf("selection routed to controller: clipboard=%q sent=%q interrupts=%d", w.Clipboard(), sent, interrupts)
	}
	w.Key(0, ui.KeyEscape)
	w.Key(0, ui.KeyEscape)
	term.Lines = make([]string, 40)
	w.refresh()
	w.Key(0, ui.KeyPageUp)
	w.Key(0, ui.KeyUp)
	w.Key(ui.Ctrl, ui.KeyC)
	if !w.HasText("[copy mode]") || interrupts != 2 || !slices.Equal(sent, []string{"\x1b"}) {
		t.Fatalf("copy mode: sent=%q interrupts=%d texts=%q", sent, interrupts, w.Texts())
	}
	w.Key(0, ui.KeyEnd)
	w.Key(0, ui.KeyDown)
	if w.HasText("[copy mode]") || !slices.Equal(sent, []string{"\x1b", "\x1b[B"}) {
		t.Fatalf("resume input: %q", sent)
	}
}

func TestTerminalImmediateReadOnlyAndSwitch(t *testing.T) {
	var sent []string
	term := &Terminal{Status: "未连接", OnSubmit: func() { t.Fatal("unexpected submit") }}
	w := newTestWindow(t, term.View, 480, 160)
	term.OnInput = func(text string) bool { sent = append(sent, text); return false }
	w.refresh()
	blocked := func() {
		t.Helper()
		w.Key(ui.Ctrl, ui.KeyC)
		w.Key(0, ui.KeyEnter)
		w.Key(0, ui.KeyTab)
		w.Key(0, ui.KeyUp)
		w.Type("拒绝")
		if active, _ := w.TextInputActive(); active || !w.HasText(term.Status) || len(sent) != 0 || term.Input != "" {
			t.Fatalf("not read-only: active=%v sent=%q input=%q texts=%q", active, sent, term.Input, w.Texts())
		}
	}
	blocked()
	term.Status = "已连接"
	w.refresh()
	w.Compose("ping", 4)
	term.Status = "会话已结束"
	w.refresh()
	blocked()
	term.Status = ""
	w.refresh()
	w.Key(0, ui.KeyEnter)
	w.Type("once")
	if !slices.Equal(sent, []string{"\r", "once"}) || term.Input != "" || len(term.History) != 0 {
		t.Fatalf("rejected input retried or fell back: %q", sent)
	}
	term.OnInput = nil
	term.History = []string{"older"}
	w.refresh()
	w.Key(0, ui.KeyUp)
	if term.Input != "older" || len(sent) != 2 {
		t.Fatalf("line editor did not return: input=%q sent=%q", term.Input, sent)
	}
}

func TestPortMapViewRendersForwardedChannels(t *testing.T) {
	p := &PortMap{
		Title: "OpenGV · 端口映射", LocalPort: "13389", Target: "10.0.0.5:3389",
		Status: "正在转发 127.0.0.1:13389 → 10.0.0.5:3389", Running: true,
		Entries: []PortMapEntry{{Channel: "#1", Target: "10.0.0.5:3389", State: "已连接"}},
		OnStart: func() {}, OnStop: func() {},
	}
	w := newTestWindow(t, p.View, 880, 560)
	for _, want := range []string{"正在转发", "#1", "10.0.0.5:3389", "已连接", "停止"} {
		if !w.HasText(want) {
			t.Fatalf("port map window is missing %q", want)
		}
	}
}
