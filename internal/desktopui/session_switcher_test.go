package desktopui

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestSessionSwitcherOnlyOffersRenderedWindows(t *testing.T) {
	const id = "204958173"
	a := &App{Nav: navSettings}
	v := &a.Account.Desktop
	v.OutgoingID = id
	v.OnShow = func(string) error { t.Fatal("unexpected show"); return nil }
	for _, phase := range []DesktopWindowPhase{DesktopWaiting, DesktopEnded} {
		v.OutgoingPhase = phase
		if rows := a.switcherRows(); len(rows) != 0 {
			t.Fatalf("phase %v listed %d windows", phase, len(rows))
		}
	}
	v.OutgoingPhase = DesktopStreaming
	a.openSessionSwitcher()
	old := a.switcherRows()[0]
	v.OutgoingWatch = true
	a.recallSwitcherRow(old)
	if !a.sessionsOpen || a.sessionsError == "" {
		t.Fatal("stale control row recalled a watch session")
	}
	v.OnShow = func(string) error { return errors.New("window no longer available") }
	a.recallSwitcherRow(a.switcherRows()[0])
	if a.sessionsError != "显示窗口失败：window no longer available" || !a.sessionsOpen {
		t.Fatal("failed activation silently dismissed")
	}
	a.closeSessionSwitcher()
	if a.sessionsError != "" {
		t.Fatal("old error on reopen")
	}
}

func TestSessionSwitcherYieldsToIncoming(t *testing.T) {
	a := &App{Nav: navSettings}
	shows, decisions, stops := 0, 0, 0
	a.LANSessionWindows = func() []LANSessionWindow {
		return []LANSessionWindow{{Address: "fixture:47000", Show: func() error { shows++; return nil }}}
	}
	a.openSessionSwitcher()
	stale := a.switcherRows()[0]
	req := &AssistanceRequest{Peer: "Fixture", Public: true, WatchOnly: true, Decide: func(bool) bool { decisions++; return true }}
	a.SetAccountAssistanceStatus(req, nil, 0)
	a.openSessionSwitcher()
	a.recallSwitcherRow(stale)
	if a.sessionsOpen || !a.assistConsentOpen || shows != 0 || decisions != 0 {
		t.Fatal("switcher displaced or answered a pending request")
	}
	s := &AssistanceSession{Peer: "Fixture", Public: true, WatchOnly: true, Disconnect: func() { stops++ }}
	a.SetAccountAssistanceStatus(nil, s, 0)
	a.assistExpanded = false
	w := newTestWindow(t, a.View, 920, 680)
	accountClick(t, w, "会话窗口")
	if a.sessionsOpen || !w.HasText("本机被观看中") || stops != 0 || len(a.switcherRows()) != 0 {
		t.Fatal("title bar did not return to local session status")
	}
	accountClick(t, w, "断开观看")
	if stops != 1 || shows != 0 || decisions != 0 {
		t.Fatalf("unexpected actions: stop=%d show=%d consent=%d", stops, shows, decisions)
	}
}

// A title-bar switcher is for windows that already exist. It must work from
// another page, without reselecting a device or requesting new access.
func TestSessionSwitcherRecallsExistingWindow(t *testing.T) {
	for _, watch := range []bool{false, true} {
		const id = "204958173"
		a := &App{Nav: navSettings}
		a.Account.Configured = true
		a.Account.SetDirectory("test", []AccountDevice{{ID: id, Name: "Studio", Online: true}})
		v := &a.Account.Desktop
		v.OutgoingID, v.OutgoingWatch, v.OutgoingPhase = id, watch, DesktopStreaming
		shows := 0
		v.OnShow = func(got string) error {
			if got != id {
				t.Fatalf("wrong session %s", got)
			}
			shows++
			return nil
		}
		v.OnConnect = func(string) { t.Fatal("new control invitation") }
		v.OnWatch = func(string) { t.Fatal("new view invitation") }
		w := newTestWindow(t, a.View, 920, 680)
		accountClick(t, w, "会话窗口")
		if !w.HasText("当前会话") {
			t.Fatal("title bar did not open the current sessions panel")
		}
		label := "显示远控窗口"
		if watch {
			label = "显示观看窗口"
		}
		accountClick(t, w, label)
		if shows != 1 || a.Nav != navSettings || w.HasText("当前会话") {
			t.Fatalf("wanted one recall, same page, panel dismissed: shows=%d nav=%d", shows, a.Nav)
		}
	}
}

// Find also returns offscreen rows. Compare the whole button with its clipped
// accessibility bounds to catch a selection hiding under the header or footer.
func focusedSwitcherRow(t *testing.T, w *testWindow, target string) ui.AccessInfo {
	t.Helper()
	for _, n := range w.AccessAll() {
		if n.Role != ui.RoleButton || !n.Focused {
			continue
		}
		b, ok := w.Find(n.Name)
		if !strings.HasSuffix(n.Name, target) || !ok || n.Offscreen || n.Bounds.H+0.5 < switcherRowHeight ||
			n.Bounds.H+0.5 < b.H || n.Bounds.W+0.5 < b.W {
			t.Fatalf("want visible focus on %q; got %q bounds=%+v visible=%+v", target, n.Name, b, n.Bounds)
		}
		return n
	}
	t.Fatalf("no focused window for %q", target)
	return ui.AccessInfo{}
}

func TestSessionSwitcherKeyboardAndViewport(t *testing.T) {
	a := &App{}
	var windows []LANSessionWindow
	var shown []string
	for i := 1; i <= 10; i++ {
		addr := fmt.Sprintf("192.0.2.%d:47000", i)
		a.Devs = append(a.Devs, Device{Addr: addr, Name: "同名工作站"})
		windows = append(windows, LANSessionWindow{addr, func() error { shown = append(shown, addr); return nil }})
	}
	a.LANSessionWindows = func() []LANSessionWindow { return windows }
	last := windows[9].Address
	if !a.SelectDevice(last) {
		t.Fatal("missing fixture device")
	}
	w := newTestWindow(t, a.View, 920, 680)
	accountClick(t, w, "会话窗口")
	focusedSwitcherRow(t, w, last)
	head, _ := w.Find("当前会话")
	w.ClickAt(ui.Point{X: head.X + 10, Y: head.Y + 12})
	focusedSwitcherRow(t, w, last)
	w.SetFocused(false)
	w.SetFocused(true)
	focusedSwitcherRow(t, w, last)
	w.Key(0, ui.KeyHome)
	focusedSwitcherRow(t, w, windows[0].Address)
	w.Key(0, ui.KeyPageDown)
	focusedSwitcherRow(t, w, windows[4].Address)
	w.Key(0, ui.KeyPageUp)
	focusedSwitcherRow(t, w, windows[0].Address)
	w.Key(0, ui.KeyUp)
	focusedSwitcherRow(t, w, last)
	w.Resize(320, 226)
	focusedSwitcherRow(t, w, last)
	w.Key(0, ui.KeyDown)
	focusedSwitcherRow(t, w, windows[0].Address)
	w.Key(0, ui.KeyEnd)
	w.Key(0, ui.KeyPageUp)
	focusedSwitcherRow(t, w, windows[8].Address)
	w.Key(0, ui.KeyPageDown)
	focusedSwitcherRow(t, w, last)
	w.Key(0, ui.KeyUp)
	focusedSwitcherRow(t, w, windows[8].Address)
	w.Key(0, ui.KeyTab)
	if !w.Focused("关闭会话列表") {
		t.Fatal("Tab did not leave the list for Close")
	}
	w.Key(ui.Shift, ui.KeyTab)
	focusedSwitcherRow(t, w, windows[8].Address)
	w.Key(0, ui.KeyEscape)
	if a.sessionsOpen || len(shown) != 0 || !w.Focused("会话窗口") {
		t.Fatalf("Escape must return to opener without showing a session: open=%v shown=%v", a.sessionsOpen, shown)
	}

	w.Resize(920, 680)
	w.Key(0, ui.KeyEnter) // Reopen from the title button, then keep Enter held.
	w.KeyRepeat(0, ui.KeyEnter)
	focusedSwitcherRow(t, w, last)
	w.Key(0, ui.KeyUp)
	w.Key(0, ui.KeyEnter)
	if a.sessionsOpen || len(shown) != 1 || shown[0] != windows[8].Address || a.Nav != navDevice || a.selected.Addr != last {
		t.Fatalf("Enter changed the device page or recalled the wrong session: shown=%v selected=%q", shown, a.selected.Addr)
	}
}

func TestSessionSwitcherRosterChangesAndFailure(t *testing.T) {
	shows := 0
	var windows []LANSessionWindow
	for i := 0; i < 8; i++ {
		windows = append(windows, LANSessionWindow{fmt.Sprintf("fixture-%d:47000", i), func() error {
			shows++
			return errors.New("fixture unavailable")
		}})
	}
	a := &App{Nav: navSettings, LANSessionWindows: func() []LANSessionWindow { return windows }}
	a.openSessionSwitcher()
	w := newTestWindow(t, a.sessionSwitcher, 260, 190)
	w.Key(0, ui.KeyDown)
	want := windows[1].Address
	windows[1], windows[7] = windows[7], windows[1]
	w.refresh()
	focusedSwitcherRow(t, w, want)
	w.Key(0, ui.KeySpace)
	if !a.sessionsOpen || shows != 1 || !w.HasText("显示窗口失败") {
		t.Fatal("failed activation must leave the dialog usable")
	}
	focusedSwitcherRow(t, w, want)
	w.KeyPress(0, ui.KeySpace)
	windows = windows[:7]
	w.refresh()
	w.KeyRelease(0, ui.KeySpace)
	focusedSwitcherRow(t, w, windows[6].Address)
	if shows != 1 || a.sessionsError != "" || w.HasText("显示窗口失败") {
		t.Fatal("removal activated a neighbour or carried over a stale error")
	}
	w.Key(0, ui.KeyEnter)
	w.KeyRepeat(0, ui.KeyEnter)
	if shows != 2 || a.sessionsError == "" {
		t.Fatal("held Enter should not repeatedly retry a failed activation")
	}
	windows = nil
	w.refresh()
	if !w.HasText("暂无可切换的会话窗口") || !w.Focused("关闭会话列表") || w.HasText("显示窗口失败") {
		t.Fatal("empty list did not fall back to Close")
	}
	w.Key(0, ui.KeyEnter)
	if a.sessionsOpen || shows != 2 {
		t.Fatal("empty dialog did not close safely")
	}
}

func TestSessionSwitcherManualScrollAndCancel(t *testing.T) {
	var windows []LANSessionWindow
	for i := 0; i < 8; i++ {
		windows = append(windows, LANSessionWindow{fmt.Sprintf("fixture-%d:47000", i), func() error {
			t.Fatal("unseen or cancelled window activated")
			return nil
		}})
	}
	a := &App{LANSessionWindows: func() []LANSessionWindow { return windows }}
	a.openSessionSwitcher()
	w := newTestWindow(t, a.sessionSwitcher, 320, 280)
	n := focusedSwitcherRow(t, w, windows[0].Address)
	w.Scroll(ui.Point{X: n.Bounds.X + 15, Y: n.Bounds.Y + 12}, 0, 2000)
	if scrolled, ok := w.AccessNamed(n.Name); !ok || !scrolled.Offscreen {
		t.Fatal("selection pinned the list against manual scrolling")
	}
	w.Key(0, ui.KeyEnter) // Reveal before confirming an unseen target.
	focusedSwitcherRow(t, w, windows[0].Address)
	w.KeyPress(0, ui.KeySpace)
	w.Key(0, ui.KeyEscape)
	w.KeyRelease(0, ui.KeySpace)
	if a.sessionsOpen {
		t.Fatal("Escape did not cancel a pending keyboard press")
	}
	a.openSessionSwitcher()
	w.refresh()
	w.ClickAt(ui.Point{X: 3, Y: 3})
	if a.sessionsOpen {
		t.Fatal("backdrop click did not dismiss the switcher")
	}
}

func TestSessionSwitcherLongNames(t *testing.T) {
	const id, addr = "204958173", "[2001:db8:1234:5678:abcd::98]:47000"
	cn := "研发部" + strings.Repeat("共享测试设备", 8) + "东区七号"
	en := "STUDIO-" + strings.Repeat("DESKTOPBUILD", 7) + "WIN-098"
	calls := 0
	a := &App{Devs: []Device{{Name: en, Addr: addr}}}
	a.Account.SetDirectory("test", []AccountDevice{{ID: id, Name: cn}})
	v := &a.Account.Desktop
	v.OutgoingID, v.OutgoingPhase, v.OutgoingWatch = id, DesktopStreaming, true
	v.OnShow = func(string) error { t.Fatal("wrong window"); return nil }
	a.LANSessionWindows = func() []LANSessionWindow {
		return []LANSessionWindow{{addr, func() error { calls++; return nil }}}
	}
	a.openSessionSwitcher()
	w := newTestWindow(t, a.sessionSwitcher, 280, 340)
	for _, item := range []struct{ name, target, kind string }{
		{cn, id, "只读观看"}, {en, addr, "局域网远控"},
	} {
		for _, scale := range []float32{1, 1.25, 1.5} {
			w.SetScale(scale)
			w.Resize(240, 180)
			focusedSwitcherRow(t, w, item.target)
		}
		w.Resize(280, 340)
		n := focusedSwitcherRow(t, w, item.target)
		name, ok := w.Find(item.name)
		endpoint, found := w.Find(item.target)
		if !ok || !found || !strings.Contains(n.Name, item.name) || n.Description != item.kind ||
			name.W < 120 || name.X+name.W > n.Bounds.X+n.Bounds.W || endpoint.W < 50 ||
			endpoint.Y < name.Y+name.H || endpoint.X+endpoint.W > n.Bounds.X+n.Bounds.W {
			t.Fatalf("bad identity layout: %q name=%+v endpoint=%+v row=%+v", n.Name, name, endpoint, n.Bounds)
		}
		w.Key(0, ui.KeyDown)
	}
	r, _ := w.Find(en)
	w.MoveTo(ui.Point{X: r.X + 5, Y: r.Y + 5})
	w.Advance(time.Second)
	if tip, ok := w.Find(en + " · " + addr); !ok || tip.X < 0 || tip.X+tip.W > 280 {
		t.Fatalf("full name and address not available on hover: %+v", tip)
	}
	w.Key(0, ui.KeyEscape)
	if a.sessionsOpen || calls != 0 {
		t.Fatal("Escape only dismissed the tooltip or activated a window")
	}
	a.openSessionSwitcher()
	w.refresh()
	accountClick(t, w, en)
	if a.sessionsOpen || calls != 1 {
		t.Fatal("clicking the name did not recall exactly its original window")
	}
}

// Find returns unabridged text even when the renderer elides it. Compare
// frames on the same tester (no platform-specific golden image): changing
// either end must change the pixels, changing only the hidden middle must not.
func TestSessionSwitcherNameKeepsBothEnds(t *testing.T) {
	const addr = "fixture:47000"
	a := &App{Devs: []Device{{Addr: addr}}, LANSessionWindows: func() []LANSessionWindow {
		return []LANSessionWindow{{addr, func() error { t.Fatal("unexpected show"); return nil }}}
	}}
	a.openSessionSwitcher()
	w := newTestWindow(t, a.sessionSwitcher, 280, 220)
	for _, part := range []string{"设计中心", "WORKSTATION"} {
		render := func(left, middle, right string) []byte {
			side := strings.Repeat(part, 5)
			a.Devs[0].Name = left + side + middle + side + right
			w.refresh()
			return bytes.Clone(w.Image().Pix)
		}
		base := render("A", "1", "01")
		if !bytes.Equal(base, render("A", "2", "01")) ||
			bytes.Equal(base, render("B", "1", "01")) || bytes.Equal(base, render("A", "1", "02")) {
			t.Fatalf("expected middle ellipsis for %q", part)
		}
	}
}
