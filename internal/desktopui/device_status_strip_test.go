package desktopui

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestDeviceStatusDisclosure(t *testing.T) {
	const id, other = "204958173", "716307182"
	for _, watch := range []bool{false, true} {
		kind, stop, otherStop := "远程控制", "断开本次远控", "结束观看"
		if watch {
			kind, stop, otherStop = "只读观看", "结束观看", "断开本次远控"
		}
		t.Run(kind, func(t *testing.T) {
			a := &App{}
			a.Account.Configured = true
			a.Account.SetDirectory("alice", []AccountDevice{{ID: id, Name: "Target", Online: true}, {ID: other, Name: "Other", Online: true}})
			a.SelectAccountDevice(id)
			v := &a.Account.Desktop
			v.OutgoingID, v.OutgoingWatch = id, watch
			var stops int
			v.OnCancel = func() { stops++ }
			v.OnConnect = func(string) { t.Fatal("disclosure started a control invitation") }
			v.OnWatch = func(string) { t.Fatal("disclosure started a watch invitation") }
			v.OnShow = func(string) error { t.Fatal("disclosure activated a remote window"); return nil }
			w := newTestWindow(t, a.View, 920, 680)
			row := "本机会话：" + kind
			if w.HasText("展开连接详情") || w.HasText(row) {
				t.Fatal("session shown before first frame")
			}
			v.OutgoingPhase = DesktopStreaming
			w.refresh()
			button, ok := w.AccessByRole(ui.RoleButton, stop)
			if !ok || button.Disabled || button.Description != kind+" · Target · 设备 ID · "+id {
				t.Fatalf("wrong action or target for %s: %q", kind, button.Description)
			}
			if w.HasText("断开所有远控") || w.HasText("被控中") || w.HasText(otherStop) ||
				!w.HasText("展开连接详情") || w.HasText(row) {
				t.Fatalf("wrong controls for collapsed %s: %q", kind, w.Texts())
			}
			accountClick(t, w, "展开连接详情")
			toggle, ok := w.AccessByRole(ui.RoleButton, "收起连接详情")
			if !ok || !toggle.Expanded || !w.HasText(row) || !w.HasText("设备 ID · "+id) || stops != 0 {
				t.Fatalf("wrong expanded row or side effect, stops=%d", stops)
			}
			accountClick(t, w, "收起连接详情")
			if w.HasText(row) {
				t.Fatal("row still shown after collapse")
			}
			accountClick(t, w, "展开连接详情")
			a.SelectAccountDevice(other)
			w.refresh()
			if w.HasText(row) || w.HasText("收起连接详情") {
				t.Fatal("previous session leaked to another device")
			}
			a.SelectAccountDevice(id)
			w.refresh()
			if !w.HasText("展开连接详情") {
				t.Fatal("selection did not reset disclosure")
			}
			accountClick(t, w, "展开连接详情")
			v.OutgoingPhase = DesktopEnded
			w.refresh()
			if w.HasText(row) || w.HasText(stop) || w.HasText("收起连接详情") {
				t.Fatal("ended session kept stale controls")
			}
			v.OutgoingPhase = DesktopStreaming
			w.refresh()
			if !w.HasText("展开连接详情") {
				t.Fatal("new session inherited old expansion")
			}
			accountClick(t, w, stop)
			if stops != 1 {
				t.Fatalf("stop dispatched %d times", stops)
			}
		})
	}
}

func TestDeviceStatusTargetsOnlySelectedSession(t *testing.T) {
	const first, second, id = "192.0.2.10:47000", "192.0.2.11:47000", "204958173"
	const name = "同名工作站"
	a := &App{Devs: []Device{{Addr: first, Name: name}, {Addr: second, Name: name}}}
	active := map[string]bool{first: true, second: true}
	a.HasControlSession = func(addr string) bool { return active[addr] }
	var disconnected []string
	a.OnDisconnectSession = func(addr string) error {
		disconnected = append(disconnected, addr)
		delete(active, addr)
		return nil
	}
	var shown string
	a.OnShowSession = func(addr string) error { shown = addr; return nil }
	a.Account.SetDirectory("alice", []AccountDevice{{ID: id, Name: name}})
	v := &a.Account.Desktop
	v.OutgoingID, v.OutgoingPhase = id, DesktopStreaming
	cancels := 0
	v.OnCancel = func() { cancels++ }
	a.SelectDevice(second)
	w := newTestWindow(t, a.View, 560, 680)
	stop, ok := w.AccessByRole(ui.RoleButton, "断开本次远控")
	if !ok || !strings.Contains(stop.Description, second) || !w.HasText("局域网 · "+second) || w.HasText("断开所有远控") {
		t.Fatal("collapsed strip must distinguish same-name LAN sessions")
	}
	accountClick(t, w, "展开连接详情")
	accountClick(t, w, "收起连接详情")
	accountClick(t, w, "显示远控窗口")
	if shown != second || len(disconnected) != 0 || cancels != 0 {
		t.Fatal("disclosure obstructed the desktop card or ended a session")
	}
	accountClick(t, w, "断开本次远控")
	if len(disconnected) != 1 || disconnected[0] != second || !active[first] || cancels != 0 || w.HasText("断开本次远控") {
		t.Fatalf("LAN stop affected other sessions: disconnected=%v cancels=%d", disconnected, cancels)
	}
	a.SelectAccountDevice(id)
	w.refresh()
	accountClick(t, w, "断开本次远控")
	if cancels != 1 || len(disconnected) != 1 || !active[first] || a.Nav != navDevice || a.selectedAccountID != id {
		t.Fatal("account stop touched LAN or changed navigation")
	}
}

func TestDeviceStatusRejectsInterruptedPress(t *testing.T) {
	const first, second, id = "192.0.2.10:47000", "192.0.2.11:47000", "204958173"
	const stop = "断开本次远控"
	a := &App{Devs: []Device{{Addr: first}, {Addr: second}}}
	a.HasControlSession = func(addr string) bool { return addr == first || addr == second }
	stops := 0
	a.OnDisconnectSession = func(string) error { stops++; return nil }
	a.Account.SetDirectory("alice", []AccountDevice{{ID: id}})
	v := &a.Account.Desktop
	v.OutgoingID, v.OutgoingPhase = id, DesktopStreaming
	v.OnCancel = func() { stops++ }
	a.SelectDevice(first)
	w := newTestWindow(t, a.View, 920, 680)
	interrupt := func(label string, change func()) {
		t.Helper()
		b, ok := w.AccessByRole(ui.RoleButton, label)
		if !ok || b.Disabled || b.Offscreen {
			t.Fatalf("expected a live %q", label)
		}
		x, y := b.Bounds.X+b.Bounds.W/2, b.Bounds.Y+b.Bounds.H/2
		w.Press(ui.Point{X: x, Y: y}, 0)
		change() // Release on the old frame, not a new click on the replacement.
		w.Release(ui.Point{X: x, Y: y})
		if stops != 0 || a.openStatus != (detailSessionKey{}) {
			t.Fatalf("interrupted %q activated a session: stops=%d open=%+v", label, stops, a.openStatus)
		}
	}
	interrupt(stop, func() { w.SetFocused(false); w.SetFocused(true) })
	interrupt(stop, func() { w.SetWindowActive(false); w.SetWindowActive(true) })
	interrupt(stop, func() { w.SetWindowHidden(true); w.SetWindowHidden(false) })
	interrupt(stop, func() { w.Key(0, ui.KeyTab) })
	interrupt(stop, func() { w.Key(0, ui.KeyTab); w.Key(ui.Shift, ui.KeyTab) })
	interrupt(stop, func() { a.SelectDevice(second) })
	interrupt(stop, func() {
		a.SetDiscoveredDevices([]Device{{Addr: first}, {Addr: second, ID: "new-device"}})
	})
	interrupt("展开连接详情", func() { a.SelectDevice(first) })
	interrupt(stop, func() { a.SelectAccountDevice(id) })
	interrupt(stop, func() { v.OutgoingWatch = true })
	interrupt("结束观看", func() { v.OnCancel = nil })
	if b, ok := w.AccessByRole(ui.RoleButton, "结束观看"); !ok || !b.Disabled {
		t.Fatal("missing account callback must not fall back to LAN")
	}
	v.OnCancel = func() { stops++ }
	w.refresh()
	accountClick(t, w, "结束观看")
	if stops != 1 {
		t.Fatalf("explicit watch stop after cancellation dispatched %d times", stops)
	}
}

func TestDeviceStatusKeyboardRequiresVisibleOriginalWindow(t *testing.T) {
	const id = "204958173"
	a := &App{}
	a.Account.SetDirectory("alice", []AccountDevice{{ID: id}})
	a.SelectAccountDevice(id)
	v := &a.Account.Desktop
	v.OutgoingID, v.OutgoingPhase = id, DesktopStreaming
	current, stops := true, 0
	v.OnCancel = func() {
		if current { // As in the controller, only the original window may be closed.
			stops++
		}
	}
	w := newTestWindow(t, a.View, 920, 680)
	accountClick(t, w, "展开连接详情")
	w.Key(ui.Shift, ui.KeyTab)
	if !w.Focused("断开本次远控") {
		t.Fatal("scoped stop is not keyboard accessible")
	}
	w.KeyPress(0, ui.KeySpace)
	current = false
	v.OnCancel = func() { stops++ }
	w.KeyRelease(0, ui.KeySpace)
	if stops != 0 {
		t.Fatal("a held key cancelled a replacement window at the same ID")
	}
	// After manual scrolling, reveal a focused but unseen target before
	// accepting a new keyboard activation.
	w.Resize(640, 420)
	w.Scroll(ui.Point{X: 400, Y: 260}, 0, 2000)
	if b, ok := w.AccessByRole(ui.RoleButton, "断开本次远控"); !ok || !b.Offscreen || !b.Focused {
		t.Fatal("expected a scrolled-off, focused button")
	}
	w.Key(0, ui.KeyEnter)
	w.KeyRepeat(0, ui.KeyEnter)
	if b, ok := w.AccessByRole(ui.RoleButton, "断开本次远控"); !ok || b.Offscreen || stops != 0 {
		t.Fatalf("unseen button should only scroll into view: stops=%d", stops)
	}
	w.Key(0, ui.KeyEnter)
	w.KeyRepeat(0, ui.KeyEnter)
	if stops != 1 {
		t.Fatalf("a fresh Enter should stop once, got %d", stops)
	}
}

func TestDeviceStatusNarrowLayout(t *testing.T) {
	const addr = "[2001:db8:1234:5678:abcd::98]:47000"
	const target = "局域网 · " + addr
	for _, tc := range []struct {
		width int
		scale float32
	}{{598, 1}, {318, 1.5}, {238, 2}} {
		t.Run(fmt.Sprintf("%d@%g", tc.width, tc.scale), func(t *testing.T) {
			a := &App{Nav: navDevice, selected: Device{Addr: addr}}
			a.HasControlSession = func(s string) bool { return s == addr }
			stops := 0
			a.OnDisconnectSession = func(string) error { stops++; return nil }
			key := detailSessionKey{addr: addr, link: deviceLinkControl}
			w := newTestFragment(t, func() {
				a.deviceStatusStrip(a.selected, key)
			}, tc.width, 300)
			w.SetScale(tc.scale)
			// Find reports unabridged text. Compare rendered pixels to ensure
			// both ends, not just the common prefix, survive elision.
			render := func(left, middle, right string) []byte {
				side := strings.Repeat("共享工作站-STUDIO-", 5)
				a.selected.Name = left + side + middle + side + right
				w.refresh()
				return bytes.Clone(w.Image().Pix)
			}
			base := render("A", "1", "01")
			if !bytes.Equal(base, render("A", "2", "01")) ||
				bytes.Equal(base, render("B", "1", "01")) || bytes.Equal(base, render("A", "1", "02")) {
				t.Fatal("expected middle ellipsis")
			}
			name, ok := w.Find(a.selected.Name)
			endpoint, found := w.Find(target)
			if !ok || !found || name.W < 50 || endpoint.W < 100 || endpoint.Y < name.Y+name.H {
				t.Fatalf("lost identity: name=%+v endpoint=%+v", name, endpoint)
			}
			w.MoveTo(ui.Point{X: name.X + 5, Y: name.Y + 5})
			w.Advance(time.Second)
			if tip, ok := w.Find(a.selected.Name + " · " + target); !ok || tip.X < 0 || tip.X+tip.W > float32(tc.width) {
				t.Fatalf("full name/address not available inside window: %+v", tip)
			}
			// Clicking straight from the tooltip must still reach the button.
			for _, label := range []string{"展开连接详情", "收起连接详情"} {
				b, ok := w.AccessByRole(ui.RoleButton, "断开本次远控")
				toggle, found := w.AccessByRole(ui.RoleButton, label)
				s, e := b.Bounds, toggle.Bounds
				if !ok || !found || s.W < 90 || s.H < 28 || e.W < 28 || e.H < 28 || s.X+s.W >= e.X ||
					e.X+e.W > float32(tc.width) || (s.Y < endpoint.Y+endpoint.H && s.X < endpoint.X+endpoint.W) {
					t.Fatalf("clipped/overlapping controls: stop=%+v toggle=%+v endpoint=%+v", s, e, endpoint)
				}
				accountClick(t, w, label)
			}
			if stops != 0 || w.HasText("本机会话：") {
				t.Fatal("toggle ended the session or left the details open")
			}
			accountClick(t, w, "断开本次远控")
			if stops != 1 {
				t.Fatalf("collapsed stop dispatched %d times", stops)
			}
		})
	}
}
